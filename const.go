package main

import (
	"time"

	model "github.com/goharbormaster/harbormaster/pkg/plugins"
)

// Fallback defaults for the operator-editable plugin settings below
// (Settings → Drydocks). Values come from PluginConfig.Settings at
// Init; these constants apply when a setting is unset or invalid.
const (
	defaultOperationTimeout = 5 * time.Minute
	defaultIPLookupTimeout  = 2 * time.Minute
	defaultIPPollInterval   = 3 * time.Second
)

var ConnectionSchema = []model.ConnFieldSchema{
	{
		Key:         "region",
		Hint:        "AWS region where nodes run, e.g. us-east-1 \u2014 subnets, AMI, and security groups must be in this region.",
		Label:       "AWS region",
		Labels:      map[string]string{"en": "AWS region"},
		Type:        "text",
		Placeholder: "us-east-1",
		Required:    true,
	},
	{
		Key:         "accessKeyId",
		Hint:        "IAM access key ID with EC2 run/stop/terminate and EBS volume permissions in this region.",
		Label:       "Access key ID",
		Labels:      map[string]string{"en": "Access key ID"},
		Type:        "text",
		Placeholder: "AKIA…",
		Required:    true,
	},
	{
		Key:         "secretAccessKey",
		Hint:        "IAM secret key paired with the access key ID (stored write-only).",
		Label:       "Secret access key",
		Labels:      map[string]string{"en": "Secret access key"},
		Type:        "password",
		Placeholder: "Secret access key",
		Required:    true,
	},
	{
		Key:         "sessionToken",
		Hint:        "Session token for temporary credentials (leave empty for long-lived keys).",
		Label:       "Session token",
		Labels:      map[string]string{"en": "Session token"},
		Type:        "password",
		Placeholder: "Temporary credentials only (optional)",
	},
	{
		Key:         "endpoint",
		Hint:        "Override the EC2 endpoint URL (empty = AWS). Use for LocalStack or a local mock in tests.",
		Label:       "Endpoint URL",
		Labels:      map[string]string{"en": "Endpoint URL"},
		Type:        "text",
		Placeholder: "Custom EC2 endpoint (empty = AWS; set for LocalStack/testing)",
	},
}

// SettingsSchema declares plugin settings editable in
// Settings → Drydocks (delivered via PluginConfig.Settings at Init).
var SettingsSchema = []model.SettingsFieldSchema{
	{
		Key:          "operationTimeoutSeconds",
		Hint:         "Per-operation API timeout in seconds (create/start/stop/delete and status polling). Raise it on slow networks.",
		Label:        "Operation timeout (seconds)",
		Labels:       map[string]string{"en": "Operation timeout (seconds)"},
		Type:         "number",
		Placeholder:  "300",
		Default:      "300",
		Description:  "Per-operation EC2 API timeout (create/delete/power, instance state polling).",
		Descriptions: map[string]string{"en": "Per-operation EC2 API timeout (create/delete/power, instance state polling)."},
	},
	{
		Key:          "ipLookupTimeoutSeconds",
		Hint:         "How long to wait for the VM IP address to appear after boot, in seconds.",
		Label:        "IP lookup timeout (seconds)",
		Labels:       map[string]string{"en": "IP lookup timeout (seconds)"},
		Type:         "number",
		Placeholder:  "120",
		Default:      "120",
		Description:  "Overall budget for GetVMIP while waiting for the instance's private IP address.",
		Descriptions: map[string]string{"en": "Overall budget for GetVMIP while waiting for the instance's private IP address."},
	},
	{
		Key:          "ipPollIntervalSeconds",
		Hint:         "Delay between IP address polls while waiting for the VM to report an address, in seconds.",
		Label:        "IP poll interval (seconds)",
		Labels:       map[string]string{"en": "IP poll interval (seconds)"},
		Type:         "number",
		Placeholder:  "3",
		Default:      "3",
		Description:  "Delay between instance polls during IP lookup and state waits.",
		Descriptions: map[string]string{"en": "Delay between instance polls during IP lookup and state waits."},
	},
}

// AdditionalSchema declares deployment-wide additional fields.
var AdditionalSchema = []model.AdditionalFieldSchema{
	{
		ConnFieldSchema: model.ConnFieldSchema{
			Key:         "image",
			Hint:        "AMI ID used when the deploy form sets no template (per-pool), e.g. ami-0123456789abcdef0.",
			Label:       "Fallback AMI",
			Labels:      map[string]string{"en": "Fallback AMI"},
			Type:        "text",
			Placeholder: "AMI ID (used when the deploy form sets no template)",
		},
	},
	{
		ConnFieldSchema: model.ConnFieldSchema{
			Key:         "instanceType",
			Hint:        "Pin every node to this instance type (empty = smallest fitting type from the built-in catalog for the pool CPU/RAM and AMI architecture).",
			Label:       "Instance type",
			Labels:      map[string]string{"en": "Instance type"},
			Type:        "text",
			Placeholder: "e.g. m6i.large (empty = smallest fitting CPU/RAM)",
		},
	},
	{
		ConnFieldSchema: model.ConnFieldSchema{
			Key:         "subnets",
			Hint:        "Subnet IDs, one per row \u2014 nodes rotate round-robin across them by node number; the subnet picks the AZ.",
			Label:       "Subnets",
			Labels:      map[string]string{"en": "Subnets"},
			Type:        "stringlist",
			Placeholder: "subnet-xxxx — click Add for more (nodes round-robin across them)",
		},
	},
	{
		ConnFieldSchema: model.ConnFieldSchema{
			Key:         "securityGroupIds",
			Hint:        "Security group IDs attached to every node \u2014 allow SSH from HarborMaster plus the Kubernetes ports between nodes.",
			Label:       "Security groups",
			Labels:      map[string]string{"en": "Security groups"},
			Type:        "stringlist",
			Placeholder: "sg-xxxx — click Add for more",
		},
	},
	{
		ConnFieldSchema: model.ConnFieldSchema{
			Key:         "keyName",
			Hint:        "Name of an EC2 key pair whose public key is injected for SSH (must match your SSH private key).",
			Label:       "Key pair name",
			Labels:      map[string]string{"en": "Key pair name"},
			Type:        "text",
			Placeholder: "EC2 key pair to inject the SSH public key from",
		},
	},
	{
		ConnFieldSchema: model.ConnFieldSchema{
			Key:         "iamInstanceProfile",
			Hint:        "Optional IAM instance profile name attached to every node.",
			Label:       "IAM instance profile",
			Labels:      map[string]string{"en": "IAM instance profile"},
			Type:        "text",
			Placeholder: "Instance profile name (optional)",
		},
	},
	{
		ConnFieldSchema: model.ConnFieldSchema{
			Key:     "publicIp",
			Hint:    "Assign a public IPv4 address to each node (nodes are still addressed by their private IP internally).",
			Label:   "Assign public IPv4",
			Labels:  map[string]string{"en": "Assign public IPv4"},
			Type:    "checkbox",
			Default: "false",
		},
	},
	{
		ConnFieldSchema: model.ConnFieldSchema{
			Key:         "maxConcurrentVMOperations",
			Hint:        "How many VM operations this drydock may run in parallel (1 = sequential, safest on small hosts).",
			Label:       "Max concurrent VM operations",
			Labels:      map[string]string{"en": "Max concurrent VM operations"},
			Type:        "number",
			Placeholder: "1",
			Default:     "1",
		},
	},
}

// PerNodeSchema declares per-network/per-disk fields: a single-subnet
// override for the node's interface and the EBS volume type (and
// encryption opt-in) for each disk.
var PerNodeSchema = []model.PerNodeFieldSchema{
	{
		ConnFieldSchema: model.ConnFieldSchema{
			Key:         "subnet",
			Hint:        "Subnet ID for this node's interface (overrides the deployment subnets list).",
			Label:       "Subnet",
			Labels:      map[string]string{"en": "Subnet"},
			Type:        "text",
			Placeholder: "Subnet ID (overrides deployment subnets)",
		},
		Target: model.PerNodeTargetNetwork,
	},
	{
		ConnFieldSchema: model.ConnFieldSchema{
			Key:         "volumeType",
			Hint:        "EBS volume type for this disk.",
			Label:       "Volume type",
			Labels:      map[string]string{"en": "Volume type"},
			Type:        "select",
			Default:     "gp3",
			Placeholder: "EBS volume type for this disk",
		},
		Options: []string{"gp3", "gp2", "io1", "io2", "st1", "sc1", "standard"},
		Target:  model.PerNodeTargetDisk,
	},
	{
		ConnFieldSchema: model.ConnFieldSchema{
			Key:     "encrypted",
			Hint:    "Encrypt this volume with the default KMS key (empty = account default behavior).",
			Label:   "Encrypted",
			Labels:  map[string]string{"en": "Encrypted"},
			Type:    "checkbox",
			Default: "false",
		},
		Target: model.PerNodeTargetDisk,
	},
}
