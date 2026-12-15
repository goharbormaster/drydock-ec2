package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	model "github.com/goharbormaster/harbormaster/pkg/plugins"
)

// --- fake EC2 Query API ---

type fakeInstance struct {
	ID         string
	ImageID    string
	Type       string
	State      string
	PrivateIP  string
	PublicIP   string
	AZ         string
	SubnetID   string
	SGs        []string
	KeyName    string
	Profile    string
	RootSize   int
	RootVolTyp string
	Tags       map[string]string
}

type fakeVolume struct {
	ID               string
	Size             int
	State            string
	Type             string
	AZ               string
	Encrypted        bool
	Tags             map[string]string
	AttachedInstance string
	AttachedDevice   string
	AttachState      string
}

type fakeEC2 struct {
	mu        sync.Mutex
	instances map[string]*fakeInstance
	volumes   map[string]*fakeVolume
	instSeq   int
	volSeq    int
	runCount  int
	subnetAZ  map[string]string
}

func newFakeEC2() *fakeEC2 {
	return &fakeEC2{
		instances: map[string]*fakeInstance{},
		volumes:   map[string]*fakeVolume{},
		subnetAZ: map[string]string{
			"subnet-a": "us-east-1a",
			"subnet-b": "us-east-1b",
		},
	}
}

func tagsXML(tags map[string]string) string {
	keys := make([]string, 0, len(tags))
	for k := range tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "<item><key>%s</key><value>%s</value></item>", k, tags[k])
	}
	return b.String()
}

func (f *fakeEC2) instanceXML(in *fakeInstance) string {
	pub := ""
	if in.PublicIP != "" {
		pub = fmt.Sprintf("<publicIpAddress>%s</publicIpAddress>", in.PublicIP)
	}
	sub := ""
	if in.SubnetID != "" {
		sub = fmt.Sprintf("<subnetId>%s</subnetId>", in.SubnetID)
	}
	return fmt.Sprintf(
		"<item><instanceId>%s</instanceId><imageId>%s</imageId><instanceType>%s</instanceType>"+
			"<privateIpAddress>%s</privateIpAddress>%s%s"+
			"<placement><availabilityZone>%s</availabilityZone></placement>"+
			"<state><code>16</code><name>%s</name></state>%s"+
			"<tagSet>%s</tagSet></item>",
		in.ID, in.ImageID, in.Type, in.PrivateIP, pub, sub, in.AZ, in.State, "", tagsXML(in.Tags),
	)
}

func (f *fakeEC2) volumeXML(v *fakeVolume) string {
	att := ""
	if v.AttachedInstance != "" {
		att = fmt.Sprintf("<item><instanceId>%s</instanceId><deviceName>%s</deviceName><status>%s</status></item>",
			v.AttachedInstance, v.AttachedDevice, v.AttachState)
	}
	return fmt.Sprintf(
		"<item><volumeId>%s</volumeId><size>%d</size><status>%s</status><volumeType>%s</volumeType>"+
			"<availabilityZone>%s</availabilityZone><attachmentSet>%s</attachmentSet><tagSet>%s</tagSet></item>",
		v.ID, v.Size, v.State, v.Type, v.AZ, att, tagsXML(v.Tags),
	)
}

func writeErr(w http.ResponseWriter, code, msg string) {
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(http.StatusBadRequest)
	fmt.Fprintf(w, `<Response><Errors><Error><Code>%s</Code><Message>%s</Message></Error></Errors><RequestID>req-1</RequestID></Response>`, code, msg)
}

func parseFilters(form url.Values) map[string]string {
	out := map[string]string{}
	for i := 1; ; i++ {
		name := form.Get(fmt.Sprintf("Filter.%d.Name", i))
		if name == "" {
			break
		}
		out[name] = form.Get(fmt.Sprintf("Filter.%d.Value.1", i))
	}
	return out
}

func indexedValues(form url.Values, prefix string) []string {
	var out []string
	for i := 1; ; i++ {
		v := form.Get(fmt.Sprintf("%s.%d", prefix, i))
		if v == "" {
			break
		}
		out = append(out, v)
	}
	return out
}

func parseTagSpecs(form url.Values, prefix string) map[string]string {
	out := map[string]string{}
	for i := 1; ; i++ {
		found := false
		for j := 1; ; j++ {
			k := form.Get(fmt.Sprintf("%s.%d.Tags.%d.Key", prefix, i, j))
			if k == "" {
				break
			}
			found = true
			out[k] = form.Get(fmt.Sprintf("%s.%d.Tags.%d.Value", prefix, i, j))
		}
		if !found {
			break
		}
	}
	return out
}

func (f *fakeEC2) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		writeErr(w, "InvalidParameter", err.Error())
		return
	}
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256") {
		writeErr(w, "AuthFailure", "missing authorization")
		return
	}
	action := r.Form.Get("Action")
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "text/xml")

	switch action {
	case "RunInstances":
		f.runCount++
		f.instSeq++
		inst := &fakeInstance{
			ID:        fmt.Sprintf("i-%08d", f.instSeq),
			ImageID:   r.Form.Get("ImageId"),
			Type:      r.Form.Get("InstanceType"),
			State:     "running",
			PrivateIP: fmt.Sprintf("10.0.1.%d", 10+f.instSeq),
			KeyName:   r.Form.Get("KeyName"),
			Profile:   r.Form.Get("IamInstanceProfile.Name"),
			Tags:      parseTagSpecs(r.Form, "TagSpecification"),
		}
		inst.SubnetID = r.Form.Get("SubnetId")
		if inst.SubnetID == "" {
			inst.SubnetID = r.Form.Get("NetworkInterface.1.SubnetId")
		}
		inst.SGs = indexedValues(r.Form, "SecurityGroupId")
		if len(inst.SGs) == 0 {
			inst.SGs = indexedValues(r.Form, "NetworkInterface.1.GroupId")
		}
		if r.Form.Get("NetworkInterface.1.AssociatePublicIpAddress") == "true" {
			inst.PublicIP = fmt.Sprintf("54.0.0.%d", 10+f.instSeq)
		}
		inst.AZ = f.subnetAZ[inst.SubnetID]
		if inst.AZ == "" {
			inst.AZ = "us-east-1a"
		}
		fmt.Sscanf(r.Form.Get("BlockDeviceMapping.1.Ebs.VolumeSize"), "%d", &inst.RootSize)
		inst.RootVolTyp = r.Form.Get("BlockDeviceMapping.1.Ebs.VolumeType")
		f.instances[inst.ID] = inst
		fmt.Fprintf(w, `<RunInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><reservationId>r-1</reservationId><instancesSet>%s</instancesSet></RunInstancesResponse>`, f.instanceXML(inst))

	case "DescribeInstances":
		var items strings.Builder
		if id := r.Form.Get("InstanceId.1"); id != "" {
			inst, ok := f.instances[id]
			if !ok {
				writeErr(w, "InvalidInstanceID.NotFound", "instance not found")
				return
			}
			items.WriteString(f.instanceXML(inst))
		} else {
			filters := parseFilters(r.Form)
			ids := make([]string, 0, len(f.instances))
			for id := range f.instances {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			for _, id := range ids {
				inst := f.instances[id]
				match := true
				for fk, fv := range filters {
					if strings.HasPrefix(fk, "tag:") && inst.Tags[strings.TrimPrefix(fk, "tag:")] != fv {
						match = false
					}
				}
				if match {
					items.WriteString(f.instanceXML(inst))
				}
			}
		}
		fmt.Fprintf(w, `<DescribeInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><reservationSet><item><reservationId>r-1</reservationId><instancesSet>%s</instancesSet></item></reservationSet></DescribeInstancesResponse>`, items.String())

	case "DescribeImages":
		imageID := r.Form.Get("ImageId.1")
		if strings.HasPrefix(imageID, "ami-missing") {
			writeErr(w, "InvalidAMIID.NotFound", "image not found")
			return
		}
		arch := "x86_64"
		if strings.HasPrefix(imageID, "ami-arm") {
			arch = "arm64"
		}
		fmt.Fprintf(w, `<DescribeImagesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><imagesSet><item><imageId>%s</imageId><architecture>%s</architecture><rootDeviceName>/dev/xvda</rootDeviceName><blockDeviceMapping><item><deviceName>/dev/xvda</deviceName><ebs><volumeSize>8</volumeSize><volumeType>gp2</volumeType></ebs></item></blockDeviceMapping></item></imagesSet></DescribeImagesResponse>`, imageID, arch)

	case "StartInstances":
		inst := f.instances[r.Form.Get("InstanceId.1")]
		if inst == nil {
			writeErr(w, "InvalidInstanceID.NotFound", "instance not found")
			return
		}
		inst.State = "running"
		fmt.Fprint(w, `<StartInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"/>`)

	case "StopInstances":
		inst := f.instances[r.Form.Get("InstanceId.1")]
		if inst == nil {
			writeErr(w, "InvalidInstanceID.NotFound", "instance not found")
			return
		}
		inst.State = "stopped"
		fmt.Fprint(w, `<StopInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"/>`)

	case "TerminateInstances":
		inst := f.instances[r.Form.Get("InstanceId.1")]
		if inst == nil {
			writeErr(w, "InvalidInstanceID.NotFound", "instance not found")
			return
		}
		inst.State = "terminated"
		fmt.Fprint(w, `<TerminateInstancesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"/>`)

	case "CreateVolume":
		f.volSeq++
		vol := &fakeVolume{
			ID:        fmt.Sprintf("vol-%08d", f.volSeq),
			State:     "available",
			Type:      r.Form.Get("VolumeType"),
			AZ:        r.Form.Get("AvailabilityZone"),
			Encrypted: r.Form.Get("Encrypted") == "true",
			Tags:      parseTagSpecs(r.Form, "TagSpecification"),
		}
		fmt.Sscanf(r.Form.Get("Size"), "%d", &vol.Size)
		f.volumes[vol.ID] = vol
		fmt.Fprintf(w, `<CreateVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><volumeId>%s</volumeId><size>%d</size><status>available</status></CreateVolumeResponse>`, vol.ID, vol.Size)

	case "DescribeVolumes":
		var items strings.Builder
		if id := r.Form.Get("VolumeId.1"); id != "" {
			vol, ok := f.volumes[id]
			if !ok {
				writeErr(w, "InvalidVolume.NotFound", "volume not found")
				return
			}
			items.WriteString(f.volumeXML(vol))
		} else {
			filters := parseFilters(r.Form)
			ids := make([]string, 0, len(f.volumes))
			for id := range f.volumes {
				ids = append(ids, id)
			}
			sort.Strings(ids)
			for _, id := range ids {
				vol := f.volumes[id]
				match := true
				for fk, fv := range filters {
					if strings.HasPrefix(fk, "tag:") && vol.Tags[strings.TrimPrefix(fk, "tag:")] != fv {
						match = false
					}
				}
				if match {
					items.WriteString(f.volumeXML(vol))
				}
			}
		}
		fmt.Fprintf(w, `<DescribeVolumesResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"><volumeSet>%s</volumeSet></DescribeVolumesResponse>`, items.String())

	case "AttachVolume":
		vol := f.volumes[r.Form.Get("VolumeId")]
		if vol == nil {
			writeErr(w, "InvalidVolume.NotFound", "volume not found")
			return
		}
		vol.AttachedInstance = r.Form.Get("InstanceId")
		vol.AttachedDevice = r.Form.Get("DeviceName")
		vol.AttachState = "attached"
		vol.State = "in-use"
		fmt.Fprint(w, `<AttachVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"/>`)

	case "DetachVolume":
		vol := f.volumes[r.Form.Get("VolumeId")]
		if vol == nil {
			writeErr(w, "InvalidVolume.NotFound", "volume not found")
			return
		}
		vol.AttachedInstance, vol.AttachedDevice, vol.AttachState = "", "", ""
		vol.State = "available"
		fmt.Fprint(w, `<DetachVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"/>`)

	case "DeleteVolume":
		delete(f.volumes, r.Form.Get("VolumeId"))
		fmt.Fprint(w, `<DeleteVolumeResponse xmlns="http://ec2.amazonaws.com/doc/2016-11-15/"/>`)

	default:
		writeErr(w, "InvalidAction", "unknown action "+action)
	}
}

func (f *fakeEC2) onlyInstance() *fakeInstance {
	for _, in := range f.instances {
		if in.State != "terminated" {
			return in
		}
	}
	return nil
}

func newTestClient(t *testing.T, fake *fakeEC2, additional map[string]string) (*EC2Client, string) {
	t.Helper()
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	c := &EC2Client{}
	err := c.Init(model.PluginConfig{
		Conn: map[string]string{
			"region":          "us-east-1",
			"accessKeyId":     "AKIDEXAMPLE",
			"secretAccessKey": "testsecret",
			"endpoint":        srv.URL,
		},
		Additional: additional,
		Settings:   map[string]string{"ipPollIntervalSeconds": "1"},
	})
	if err != nil {
		t.Fatalf("Init: %v", err)
	}
	return c, srv.URL
}

func TestCreateVM(t *testing.T) {
	fake := newFakeEC2()
	client, _ := newTestClient(t, fake, map[string]string{
		"subnets":          "subnet-a,subnet-b",
		"securityGroupIds": "sg-1",
		"keyName":          "kp",
	})
	cfg := model.CreateVMArgs{
		VMArgs:   model.VMArgs{ClusterName: "edge", Name: "edge-worker-02.k8s.local"},
		CPU:      2,
		RAM:      4096,
		Template: "ami-123",
		Disks: []model.Disk{
			{SizeGB: 20, DiskConfig: map[string]string{"volumeType": "gp2"}},
			{SizeGB: 30, DiskConfig: map[string]string{"volumeType": "io2", "encrypted": "true"}},
		},
	}
	if err := client.CreateVM(cfg); err != nil {
		t.Fatalf("CreateVM: %v", err)
	}
	inst := fake.onlyInstance()
	if inst == nil {
		t.Fatal("no instance created")
	}
	if inst.Type != "t3.medium" {
		t.Errorf("instance type = %q, want t3.medium (smallest 2vCPU/4096MiB fit)", inst.Type)
	}
	if inst.SubnetID != "subnet-b" {
		t.Errorf("subnet = %q, want subnet-b (node 02 round-robin)", inst.SubnetID)
	}
	if inst.AZ != "us-east-1b" {
		t.Errorf("AZ = %q, want us-east-1b", inst.AZ)
	}
	if inst.RootSize != 20 || inst.RootVolTyp != "gp2" {
		t.Errorf("root disk = %d/%s, want 20/gp2", inst.RootSize, inst.RootVolTyp)
	}
	if inst.Tags["Name"] != "edge-worker-02.k8s.local" || inst.Tags["HarborMasterCluster"] != "edge" || inst.Tags["HarborMasterManaged"] != "true" {
		t.Errorf("tags = %v", inst.Tags)
	}
	if len(inst.SGs) != 1 || inst.SGs[0] != "sg-1" || inst.KeyName != "kp" {
		t.Errorf("sg/key = %v/%q", inst.SGs, inst.KeyName)
	}
	if len(fake.volumes) != 1 {
		t.Fatalf("volumes = %d, want 1 data volume", len(fake.volumes))
	}
	for _, vol := range fake.volumes {
		if vol.Size != 30 || vol.Type != "io2" || !vol.Encrypted {
			t.Errorf("data volume = %+v", vol)
		}
		if vol.AttachedInstance != inst.ID || vol.AttachedDevice != "/dev/xvdf" {
			t.Errorf("attachment = %s at %s, want %s at /dev/xvdf", vol.AttachedInstance, vol.AttachedDevice, inst.ID)
		}
		if vol.AZ != "us-east-1b" {
			t.Errorf("volume AZ = %q, want us-east-1b", vol.AZ)
		}
	}
	ip, err := client.GetVMIP(model.VMArgs{Name: cfg.Name})
	if err != nil || ip != inst.PrivateIP {
		t.Errorf("GetVMIP = %q err=%v, want %q", ip, err, inst.PrivateIP)
	}
	st, err := client.GetVMPowerState(model.VMArgs{Name: cfg.Name})
	if err != nil || st != model.PowerStateOn {
		t.Errorf("power = %v err=%v, want On", st, err)
	}
}

func TestCreateVMResumeAndForce(t *testing.T) {
	fake := newFakeEC2()
	client, _ := newTestClient(t, fake, map[string]string{"subnets": "subnet-a"})
	cfg := model.CreateVMArgs{
		VMArgs:   model.VMArgs{ClusterName: "edge", Name: "edge-cp-01.k8s.local"},
		CPU:      2,
		RAM:      8192,
		Template: "ami-123",
		Disks:    []model.Disk{{SizeGB: 20}, {SizeGB: 10}},
	}
	if err := client.CreateVM(cfg); err != nil {
		t.Fatalf("CreateVM #1: %v", err)
	}
	firstID := fake.onlyInstance().ID
	if err := client.CreateVM(cfg); err != nil {
		t.Fatalf("CreateVM resume: %v", err)
	}
	if fake.runCount != 1 {
		t.Fatalf("runCount = %d after resume, want 1", fake.runCount)
	}
	cfg.Force = true
	if err := client.CreateVM(cfg); err != nil {
		t.Fatalf("CreateVM force: %v", err)
	}
	if fake.runCount != 2 {
		t.Fatalf("runCount = %d after force, want 2", fake.runCount)
	}
	if fake.instances[firstID].State != "terminated" {
		t.Errorf("old instance state = %q, want terminated", fake.instances[firstID].State)
	}
	// Old data volume must be gone; exactly the new one remains.
	if len(fake.volumes) != 1 {
		t.Fatalf("volumes = %d, want 1 (new)", len(fake.volumes))
	}
	for _, vol := range fake.volumes {
		if vol.AttachedInstance == firstID {
			t.Errorf("stale volume still attached to terminated instance")
		}
	}
}

func TestStopStartAndDelete(t *testing.T) {
	fake := newFakeEC2()
	client, _ := newTestClient(t, fake, map[string]string{"subnets": "subnet-a"})
	cfg := model.CreateVMArgs{
		VMArgs:   model.VMArgs{ClusterName: "edge", Name: "edge-worker-01.k8s.local"},
		CPU:      2,
		RAM:      4096,
		Template: "ami-123",
		Disks:    []model.Disk{{SizeGB: 20}, {SizeGB: 15}},
	}
	if err := client.CreateVM(cfg); err != nil {
		t.Fatalf("CreateVM: %v", err)
	}
	vm := model.VMArgs{Name: cfg.Name}
	if err := client.StopVM(vm); err != nil {
		t.Fatalf("StopVM: %v", err)
	}
	if st, _ := client.GetVMPowerState(vm); st != model.PowerStateOff {
		t.Errorf("power after stop = %v, want Off", st)
	}
	if err := client.StartVM(vm); err != nil {
		t.Fatalf("StartVM: %v", err)
	}
	if st, _ := client.GetVMPowerState(vm); st != model.PowerStateOn {
		t.Errorf("power after start = %v, want On", st)
	}
	if err := client.DeleteVM(model.DeleteVMArgs{VMArgs: vm}); err != nil {
		t.Fatalf("DeleteVM: %v", err)
	}
	if fake.onlyInstance() != nil {
		t.Error("instance still live after DeleteVM")
	}
	if len(fake.volumes) != 0 {
		t.Errorf("volumes left = %d, want 0", len(fake.volumes))
	}
	// Idempotent second delete (instance gone, no volumes).
	vm.ClusterName = "edge"
	if err := client.DeleteVM(model.DeleteVMArgs{VMArgs: vm}); err != nil {
		t.Errorf("second DeleteVM: %v", err)
	}
}

func TestSubnetOverridePerNode(t *testing.T) {
	fake := newFakeEC2()
	client, _ := newTestClient(t, fake, map[string]string{"subnets": "subnet-a"})
	cfg := model.CreateVMArgs{
		VMArgs:   model.VMArgs{ClusterName: "edge", Name: "edge-worker-01.k8s.local"},
		CPU:      4,
		RAM:      8192,
		Template: "ami-123",
		Networks: []model.Network{{NetworkConfig: map[string]string{"subnet": "subnet-b"}}},
	}
	if err := client.CreateVM(cfg); err != nil {
		t.Fatalf("CreateVM: %v", err)
	}
	if inst := fake.onlyInstance(); inst.SubnetID != "subnet-b" {
		t.Errorf("subnet = %q, want per-node override subnet-b", inst.SubnetID)
	}
}

func TestInstanceTypeResolution(t *testing.T) {
	cases := []struct {
		arch     string
		cpu, ram int
		override string
		want     string
		wantErr  bool
	}{
		{"x86_64", 2, 4096, "", "t3.medium", false},
		{"x86_64", 2, 8192, "", "t3.large", false},
		{"x86_64", 16, 65536, "", "m5.4xlarge", false},
		{"arm64", 2, 8192, "", "t4g.large", false},
		{"arm64", 4, 16384, "", "t4g.xlarge", false},
		{"arm64", 8, 32768, "", "m6g.2xlarge", false},
		{"", 1, 1024, "", "t3.micro", false},
		{"x86_64", 2, 4096, "m6i.large", "m6i.large", false},
		{"x86_64", 64, 4096, "", "", true},
	}
	for _, tc := range cases {
		got, err := resolveInstanceType(tc.arch, tc.cpu, tc.ram, tc.override)
		if tc.wantErr {
			if err == nil {
				t.Errorf("resolve(%s,%d,%d) = %q, want error", tc.arch, tc.cpu, tc.ram, got)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("resolve(%s,%d,%d,%q) = %q err=%v, want %q", tc.arch, tc.cpu, tc.ram, tc.override, got, err, tc.want)
		}
	}
}

func TestSignerStructureAndDeterminism(t *testing.T) {
	fixed := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	c := &EC2Client{region: "us-east-1", accessKey: "AKIDEXAMPLE", secretKey: "secret", token: "tok", now: func() time.Time { return fixed }}
	sign := func(body string) string {
		req, _ := http.NewRequest(http.MethodPost, "https://ec2.us-east-1.amazonaws.com/", strings.NewReader(body))
		req.Header.Set("Content-Type", ec2ContentType)
		c.sign(req, body)
		return req.Header.Get("Authorization")
	}
	a1 := sign("Action=DescribeInstances&Version=2016-11-15")
	a2 := sign("Action=DescribeInstances&Version=2016-11-15")
	if a1 != a2 {
		t.Errorf("signing not deterministic:\n%s\n%s", a1, a2)
	}
	if !strings.HasPrefix(a1, "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20240102/us-east-1/ec2/aws4_request, SignedHeaders=content-type;host;x-amz-date;x-amz-security-token, Signature=") {
		t.Errorf("unexpected Authorization header: %s", a1)
	}
	if a3 := sign("Action=RunInstances&Version=2016-11-15"); a3 == a1 {
		t.Error("changing the body must change the signature")
	}
	c2 := &EC2Client{region: "us-east-1", accessKey: "AKIDEXAMPLE", secretKey: "othersecret", now: func() time.Time { return fixed }}
	req, _ := http.NewRequest(http.MethodPost, "https://ec2.us-east-1.amazonaws.com/", strings.NewReader("Action=DescribeInstances&Version=2016-11-15"))
	req.Header.Set("Content-Type", ec2ContentType)
	c2.sign(req, "Action=DescribeInstances&Version=2016-11-15")
	if req.Header.Get("Authorization") == a1 {
		t.Error("changing the secret (and dropping the token header) must change the signature")
	}
}
