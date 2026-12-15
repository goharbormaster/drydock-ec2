package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	model "github.com/goharbormaster/harbormaster/pkg/plugins"
)

var errInstanceNotFound = errors.New("instance not found")

// splitCommaList parses a comma-separated additional-field value:
// trims entries, drops empties, de-duplicates preserving order.
func splitCommaList(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		v := strings.TrimSpace(part)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// nodeIndexFromName extracts the 0-based node index from a generated
// node name (`...-03.k8s.local` → 2). Unparseable names yield 0.
func nodeIndexFromName(name string) int {
	base := name
	if i := strings.Index(base, "."); i >= 0 {
		base = base[:i]
	}
	parts := strings.Split(base, "-")
	n, err := strconv.Atoi(parts[len(parts)-1])
	if err != nil || n < 1 {
		return 0
	}
	return n - 1
}

type ec2Tag struct {
	Key   string `xml:"key"`
	Value string `xml:"value"`
}

type ec2Tags []ec2Tag

func (t ec2Tags) get(key string) string {
	for _, tag := range t {
		if tag.Key == key {
			return tag.Value
		}
	}
	return ""
}

type ec2Instance struct {
	ID        string  `xml:"instanceId"`
	ImageID   string  `xml:"imageId"`
	Type      string  `xml:"instanceType"`
	State     string  `xml:"state>name"`
	PrivateIP string  `xml:"privateIpAddress"`
	PublicIP  string  `xml:"publicIpAddress"`
	AZ        string  `xml:"placement>availabilityZone"`
	SubnetID  string  `xml:"subnetId"`
	Tags      ec2Tags `xml:"tagSet>item"`
}

func (in *ec2Instance) gone() bool {
	return in.State == "terminated" || in.State == "shutting-down"
}

type ec2Volume struct {
	ID          string `xml:"volumeId"`
	Size        int    `xml:"size"`
	State       string `xml:"status"`
	Type        string `xml:"volumeType"`
	AZ          string `xml:"availabilityZone"`
	Attachments []struct {
		InstanceID string `xml:"instanceId"`
		DeviceName string `xml:"deviceName"`
		State      string `xml:"status"`
	} `xml:"attachmentSet>item"`
	Tags ec2Tags `xml:"tagSet>item"`
}

// findInstance locates the live instance for a node by its Name tag
// (plus the HarborMasterManaged marker), skipping terminated ones.
func (c *EC2Client) findInstance(ctx context.Context, name string) (*ec2Instance, error) {
	params := url.Values{}
	params.Set("Filter.1.Name", "tag:Name")
	params.Set("Filter.1.Value.1", name)
	params.Set("Filter.2.Name", "tag:HarborMasterManaged")
	params.Set("Filter.2.Value.1", "true")
	var resp struct {
		Reservations []struct {
			Instances []ec2Instance `xml:"instancesSet>item"`
		} `xml:"reservationSet>item"`
	}
	if err := c.doEC2(ctx, "DescribeInstances", params, &resp); err != nil {
		return nil, err
	}
	for _, r := range resp.Reservations {
		for i := range r.Instances {
			inst := &r.Instances[i]
			if inst.Tags.get("Name") != name || inst.gone() {
				continue
			}
			return inst, nil
		}
	}
	return nil, errInstanceNotFound
}

func (c *EC2Client) describeInstanceByID(ctx context.Context, id string) (*ec2Instance, error) {
	params := url.Values{}
	params.Set("InstanceId.1", id)
	var resp struct {
		Reservations []struct {
			Instances []ec2Instance `xml:"instancesSet>item"`
		} `xml:"reservationSet>item"`
	}
	if err := c.doEC2(ctx, "DescribeInstances", params, &resp); err != nil {
		return nil, err
	}
	for _, r := range resp.Reservations {
		for i := range r.Instances {
			return &r.Instances[i], nil
		}
	}
	return nil, errInstanceNotFound
}

// waitInstance polls until the instance reaches one of want states.
func (c *EC2Client) waitInstance(ctx context.Context, id string, want ...string) (*ec2Instance, error) {
	for {
		inst, err := c.describeInstanceByID(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, w := range want {
			if inst.State == w {
				return inst, nil
			}
		}
		if inst.State == "terminated" || inst.State == "shutting-down" {
			wantRunning := false
			for _, w := range want {
				if w == "running" {
					wantRunning = true
				}
			}
			if wantRunning {
				return inst, fmt.Errorf("instance %s entered %s state while waiting to run", id, inst.State)
			}
		}
		select {
		case <-ctx.Done():
			return inst, ctx.Err()
		case <-time.After(c.pollInterval()):
		}
	}
}

type ec2ImageInfo struct {
	RootDeviceName string
	Architecture   string
	DefVolSizeGB   int
	DefVolType     string
}

func (c *EC2Client) describeImage(ctx context.Context, imageID string) (*ec2ImageInfo, error) {
	params := url.Values{}
	params.Set("ImageId.1", imageID)
	var resp struct {
		Images []struct {
			Architecture   string `xml:"architecture"`
			RootDeviceName string `xml:"rootDeviceName"`
			BlockDevices   []struct {
				DeviceName string `xml:"deviceName"`
				EBS        struct {
					VolumeSize int    `xml:"volumeSize"`
					VolumeType string `xml:"volumeType"`
				} `xml:"ebs"`
			} `xml:"blockDeviceMapping>item"`
		} `xml:"imagesSet>item"`
	}
	if err := c.doEC2(ctx, "DescribeImages", params, &resp); err != nil {
		return nil, fmt.Errorf("describing image %q: %w", imageID, err)
	}
	if len(resp.Images) == 0 {
		return nil, fmt.Errorf("image %q not found", imageID)
	}
	img := resp.Images[0]
	info := &ec2ImageInfo{
		RootDeviceName: img.RootDeviceName,
		Architecture:   img.Architecture,
	}
	if info.RootDeviceName == "" {
		info.RootDeviceName = "/dev/xvda"
	}
	for _, bd := range img.BlockDevices {
		if bd.DeviceName == info.RootDeviceName {
			info.DefVolSizeGB = bd.EBS.VolumeSize
			info.DefVolType = bd.EBS.VolumeType
			break
		}
	}
	return info, nil
}

func diskVolumeType(d model.Disk, fallback string) string {
	if t := strings.TrimSpace(d.DiskConfig["volumeType"]); t != "" {
		return t
	}
	if fallback != "" {
		return fallback
	}
	return "gp3"
}

func diskEncrypted(d model.Disk) bool {
	return strings.EqualFold(strings.TrimSpace(d.DiskConfig["encrypted"]), "true")
}

func (c *EC2Client) CreateVM(cfg model.CreateVMArgs) error {
	ctx, cancel := context.WithTimeout(context.Background(), c.opTimeout())
	defer cancel()

	imageRef := strings.TrimSpace(cfg.Template)
	if imageRef == "" {
		imageRef = strings.TrimSpace(c.additional["image"])
	}
	if imageRef == "" {
		return fmt.Errorf("no AMI given: set the deploy template or the image additional field")
	}

	existing, err := c.findInstance(ctx, cfg.Name)
	if err != nil && !errors.Is(err, errInstanceNotFound) {
		return fmt.Errorf("looking up instance %q: %w", cfg.Name, err)
	}
	if existing != nil {
		if !cfg.Force {
			slog.Info("instance already exists and force=false, resuming it", "cluster", cfg.ClusterName, "name", cfg.Name, "id", existing.ID)
			return c.startInstance(ctx, existing)
		}
		if err := c.deleteInstanceAndVolumes(ctx, cfg.ClusterName, existing); err != nil {
			return fmt.Errorf("deleting existing instance %q for recreate: %w", cfg.Name, err)
		}
	}

	img, err := c.describeImage(ctx, imageRef)
	if err != nil {
		return err
	}
	instanceType, err := resolveInstanceType(img.Architecture, cfg.CPU, cfg.RAM, c.additional["instanceType"])
	if err != nil {
		return err
	}

	// Placement: subnets rotate round-robin by node number; the
	// per-node network field overrides with a single subnet.
	nodeIdx := nodeIndexFromName(cfg.Name)
	subnet := ""
	if len(cfg.Networks) > 0 {
		subnet = strings.TrimSpace(cfg.Networks[0].NetworkConfig["subnet"])
	}
	if subnet == "" {
		if list := splitCommaList(c.additional["subnets"]); len(list) > 0 {
			subnet = list[nodeIdx%len(list)]
		}
	}
	sgIDs := splitCommaList(c.additional["securityGroupIds"])
	publicIP := strings.EqualFold(strings.TrimSpace(c.additional["publicIp"]), "true")

	params := url.Values{}
	params.Set("ImageId", imageRef)
	params.Set("InstanceType", instanceType)
	params.Set("MinCount", "1")
	params.Set("MaxCount", "1")
	if k := strings.TrimSpace(c.additional["keyName"]); k != "" {
		params.Set("KeyName", k)
	}
	if p := strings.TrimSpace(c.additional["iamInstanceProfile"]); p != "" {
		params.Set("IamInstanceProfile.Name", p)
	}
	if publicIP {
		// Public-IP association only exists on the network-interface
		// spec; carry subnet/SGs there too (no top-level duplicates).
		params.Set("NetworkInterface.1.DeviceIndex", "0")
		params.Set("NetworkInterface.1.AssociatePublicIpAddress", "true")
		if subnet != "" {
			params.Set("NetworkInterface.1.SubnetId", subnet)
		}
		setIndexed(params, "NetworkInterface.1.GroupId", sgIDs)
	} else {
		if subnet != "" {
			params.Set("SubnetId", subnet)
		}
		setIndexed(params, "SecurityGroupId", sgIDs)
	}

	// Root disk from Disks[0] (size/type/encryption), sized against
	// the AMI's own root device.
	rootVolType := "gp3"
	rootSize := img.DefVolSizeGB
	if len(cfg.Disks) > 0 {
		root := cfg.Disks[0]
		rootVolType = diskVolumeType(root, img.DefVolType)
		if root.SizeGB > 0 {
			rootSize = root.SizeGB
		}
	} else if img.DefVolType != "" {
		rootVolType = img.DefVolType
	}
	params.Set("BlockDeviceMapping.1.DeviceName", img.RootDeviceName)
	params.Set("BlockDeviceMapping.1.Ebs.DeleteOnTermination", "true")
	params.Set("BlockDeviceMapping.1.Ebs.VolumeType", rootVolType)
	if rootSize > 0 {
		params.Set("BlockDeviceMapping.1.Ebs.VolumeSize", strconv.Itoa(rootSize))
	}
	if len(cfg.Disks) > 0 && diskEncrypted(cfg.Disks[0]) {
		params.Set("BlockDeviceMapping.1.Ebs.Encrypted", "true")
	}

	// Identification tags.
	tagSpecs := []struct{ k, v string }{
		{"Name", cfg.Name},
		{"HarborMasterCluster", cfg.ClusterName},
		{"HarborMasterManaged", "true"},
	}
	params.Set("TagSpecification.1.ResourceType", "instance")
	for i, t := range tagSpecs {
		prefix := fmt.Sprintf("TagSpecification.1.Tags.%d", i+1)
		params.Set(prefix+".Key", t.k)
		params.Set(prefix+".Value", t.v)
	}

	var created struct {
		Instances []ec2Instance `xml:"instancesSet>item"`
	}
	slog.Info("launching instance", "cluster", cfg.ClusterName, "name", cfg.Name, "image", imageRef, "type", instanceType, "subnet", subnet)
	if err := c.doEC2(ctx, "RunInstances", params, &created); err != nil {
		return fmt.Errorf("run instance %q: %w", cfg.Name, err)
	}
	if len(created.Instances) == 0 {
		return fmt.Errorf("run instance %q: empty response", cfg.Name)
	}
	inst, err := c.waitInstance(ctx, created.Instances[0].ID, "running")
	if err != nil {
		return fmt.Errorf("waiting for instance %q to run: %w", cfg.Name, err)
	}

	// Data disks: tagged EBS volumes created in the instance AZ and
	// attached as /dev/xvdf, /dev/xvdg, …
	for i, disk := range cfg.Disks {
		if i == 0 {
			continue
		}
		if err := c.attachDataVolume(ctx, cfg, inst, i, disk); err != nil {
			return err
		}
	}
	return nil
}

func (c *EC2Client) attachDataVolume(ctx context.Context, cfg model.CreateVMArgs, inst *ec2Instance, idx int, disk model.Disk) error {
	sizeGB := disk.SizeGB
	if sizeGB <= 0 {
		sizeGB = 10
	}
	volType := diskVolumeType(disk, "")
	params := url.Values{}
	params.Set("AvailabilityZone", inst.AZ)
	params.Set("Size", strconv.Itoa(sizeGB))
	params.Set("VolumeType", volType)
	if diskEncrypted(disk) {
		params.Set("Encrypted", "true")
	}
	params.Set("TagSpecification.1.ResourceType", "volume")
	volTags := []struct{ k, v string }{
		{"Name", fmt.Sprintf("%s-data-%d", cfg.Name, idx)},
		{"HarborMasterCluster", cfg.ClusterName},
		{"HarborMasterNode", cfg.Name},
		{"HarborMasterDisk", strconv.Itoa(idx)},
	}
	for i, t := range volTags {
		prefix := fmt.Sprintf("TagSpecification.1.Tags.%d", i+1)
		params.Set(prefix+".Key", t.k)
		params.Set(prefix+".Value", t.v)
	}
	var created struct {
		VolumeID string `xml:"volumeId"`
	}
	if err := c.doEC2(ctx, "CreateVolume", params, &created); err != nil {
		return fmt.Errorf("create data volume for %q disk %d: %w", cfg.Name, idx, err)
	}
	if err := c.waitVolumeState(ctx, created.VolumeID, "available"); err != nil {
		return fmt.Errorf("waiting for data volume %s: %w", created.VolumeID, err)
	}
	device := fmt.Sprintf("/dev/xvd%c", 'f'+rune(idx-1))
	ap := url.Values{}
	ap.Set("InstanceId", inst.ID)
	ap.Set("VolumeId", created.VolumeID)
	ap.Set("DeviceName", device)
	if err := c.doEC2(ctx, "AttachVolume", ap, nil); err != nil {
		return fmt.Errorf("attaching data volume %s to %q at %s: %w", created.VolumeID, cfg.Name, device, err)
	}
	if err := c.waitVolumeAttached(ctx, created.VolumeID, inst.ID); err != nil {
		return fmt.Errorf("waiting for data volume %s to attach: %w", created.VolumeID, err)
	}
	slog.Info("attached data volume", "server", cfg.Name, "volume", created.VolumeID, "device", device)
	return nil
}

func (c *EC2Client) describeVolume(ctx context.Context, id string) (*ec2Volume, error) {
	params := url.Values{}
	params.Set("VolumeId.1", id)
	var resp struct {
		Volumes []ec2Volume `xml:"volumeSet>item"`
	}
	if err := c.doEC2(ctx, "DescribeVolumes", params, &resp); err != nil {
		return nil, err
	}
	if len(resp.Volumes) == 0 {
		return nil, fmt.Errorf("volume %s not found", id)
	}
	return &resp.Volumes[0], nil
}

func (c *EC2Client) waitVolumeState(ctx context.Context, id, want string) error {
	for {
		vol, err := c.describeVolume(ctx, id)
		if err != nil {
			return err
		}
		if vol.State == want {
			return nil
		}
		if vol.State == "error" {
			return fmt.Errorf("volume %s entered error state", id)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.pollInterval()):
		}
	}
}

func (c *EC2Client) waitVolumeAttached(ctx context.Context, id, instanceID string) error {
	for {
		vol, err := c.describeVolume(ctx, id)
		if err != nil {
			return err
		}
		for _, a := range vol.Attachments {
			if a.InstanceID == instanceID && a.State == "attached" {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.pollInterval()):
		}
	}
}

// listNodeVolumes returns the data volumes tagged for a node (also
// finds orphans whose instance is already gone).
func (c *EC2Client) listNodeVolumes(ctx context.Context, clusterName, nodeName string) ([]ec2Volume, error) {
	params := url.Values{}
	params.Set("Filter.1.Name", "tag:HarborMasterNode")
	params.Set("Filter.1.Value.1", nodeName)
	if clusterName != "" {
		params.Set("Filter.2.Name", "tag:HarborMasterCluster")
		params.Set("Filter.2.Value.1", clusterName)
	}
	var resp struct {
		Volumes []ec2Volume `xml:"volumeSet>item"`
	}
	if err := c.doEC2(ctx, "DescribeVolumes", params, &resp); err != nil {
		return nil, err
	}
	return resp.Volumes, nil
}

// deleteInstanceAndVolumes terminates the instance, waits for it to
// be gone, then deletes the node's tagged data volumes.
func (c *EC2Client) deleteInstanceAndVolumes(ctx context.Context, clusterName string, inst *ec2Instance) error {
	volumes, verr := c.listNodeVolumes(ctx, clusterName, inst.Tags.get("Name"))
	if verr != nil {
		slog.Warn("listing node volumes before delete failed", "instance", inst.ID, "error", verr)
	}
	params := url.Values{}
	params.Set("InstanceId.1", inst.ID)
	if err := c.doEC2(ctx, "TerminateInstances", params, nil); err != nil {
		var apiErr *ec2APIError
		if !errors.As(err, &apiErr) || apiErr.Code != "InvalidInstanceID.NotFound" {
			return err
		}
	}
	// Wait until terminated (or no longer describable).
	for {
		cur, err := c.describeInstanceByID(ctx, inst.ID)
		if err != nil || cur.State == "terminated" {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.pollInterval()):
		}
	}
	for _, vol := range volumes {
		c.deleteVolume(ctx, vol.ID)
	}
	return nil
}

func (c *EC2Client) deleteVolume(ctx context.Context, id string) {
	// Detach first if still attached (post-termination attachments
	// linger briefly), then delete. Failures are logged, not fatal:
	// DeleteVM must stay idempotent.
	if vol, err := c.describeVolume(ctx, id); err == nil {
		for _, a := range vol.Attachments {
			if a.State == "attached" || a.State == "attaching" {
				dp := url.Values{}
				dp.Set("InstanceId", a.InstanceID)
				dp.Set("VolumeId", id)
				dp.Set("DeviceName", a.DeviceName)
				if err := c.doEC2(ctx, "DetachVolume", dp, nil); err != nil {
					slog.Warn("detaching volume before delete failed", "volume", id, "error", err)
				}
			}
		}
	}
	params := url.Values{}
	params.Set("VolumeId", id)
	if err := c.doEC2(ctx, "DeleteVolume", params, nil); err != nil {
		slog.Warn("deleting volume failed", "volume", id, "error", err)
	}
}

func (c *EC2Client) DeleteVM(cfg model.DeleteVMArgs) error {
	ctx, cancel := context.WithTimeout(context.Background(), c.opTimeout())
	defer cancel()
	inst, err := c.findInstance(ctx, cfg.Name)
	if errors.Is(err, errInstanceNotFound) {
		// Instance already gone: still clean up orphaned data volumes.
		if vols, verr := c.listNodeVolumes(ctx, cfg.ClusterName, cfg.Name); verr == nil {
			for _, vol := range vols {
				c.deleteVolume(ctx, vol.ID)
			}
		}
		slog.Debug("instance not found, skipping deletion", "cluster", cfg.ClusterName, "name", cfg.Name)
		return nil
	}
	if err != nil {
		return fmt.Errorf("looking up instance %q: %w", cfg.Name, err)
	}
	if err := c.deleteInstanceAndVolumes(ctx, cfg.ClusterName, inst); err != nil {
		return err
	}
	slog.Info("terminated instance", "cluster", cfg.ClusterName, "name", cfg.Name, "id", inst.ID)
	return nil
}

func (c *EC2Client) GetVMIP(cfg model.VMArgs) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.ipTimeout())
	defer cancel()
	for {
		inst, err := c.findInstance(ctx, cfg.Name)
		if err == nil {
			if inst.PrivateIP != "" {
				return inst.PrivateIP, nil
			}
			if inst.PublicIP != "" {
				return inst.PublicIP, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("timed out waiting for an IP for instance %q", cfg.Name)
		case <-time.After(c.pollInterval()):
		}
	}
}

func (c *EC2Client) startInstance(ctx context.Context, inst *ec2Instance) error {
	if inst.State == "running" {
		return nil
	}
	params := url.Values{}
	params.Set("InstanceId.1", inst.ID)
	if err := c.doEC2(ctx, "StartInstances", params, nil); err != nil {
		if strings.Contains(err.Error(), "already") {
			return nil
		}
		return err
	}
	_, err := c.waitInstance(ctx, inst.ID, "running")
	return err
}

func (c *EC2Client) StartVM(cfg model.VMArgs) error {
	ctx, cancel := context.WithTimeout(context.Background(), c.opTimeout())
	defer cancel()
	inst, err := c.findInstance(ctx, cfg.Name)
	if err != nil {
		return err
	}
	return c.startInstance(ctx, inst)
}

func (c *EC2Client) StopVM(cfg model.VMArgs) error {
	ctx, cancel := context.WithTimeout(context.Background(), c.opTimeout())
	defer cancel()
	inst, err := c.findInstance(ctx, cfg.Name)
	if err != nil {
		return err
	}
	if inst.State == "stopped" {
		return nil
	}
	params := url.Values{}
	params.Set("InstanceId.1", inst.ID)
	if err := c.doEC2(ctx, "StopInstances", params, nil); err != nil {
		return err
	}
	_, err = c.waitInstance(ctx, inst.ID, "stopped")
	return err
}

func (c *EC2Client) GetVMPowerState(cfg model.VMArgs) (model.PowerState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.opTimeout())
	defer cancel()
	inst, err := c.findInstance(ctx, cfg.Name)
	if err != nil {
		return model.PowerStateUnknown, err
	}
	switch inst.State {
	case "running":
		return model.PowerStateOn, nil
	case "stopped":
		return model.PowerStateOff, nil
	default:
		return model.PowerStateUnknown, nil
	}
}
