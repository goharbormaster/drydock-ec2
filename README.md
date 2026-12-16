# AWS EC2 Drydock

<a href="#contributors"><img src="https://img.shields.io/badge/all_contributors-0-orange.svg?style=flat-square" alt="All Contributors"></a>

Provisions Kubernetes nodes as EC2 instances via a hand-rolled EC2 Query API client (form POST + SigV4 signing, XML responses) — no AWS SDK dependency, pure Go like the other drydocks.

The deploy form's **template** is an AMI ID. CPU/RAM come from the deploy form (mapped to the smallest fitting instance type from a built-in catalog matching the AMI architecture, unless pinned); the first disk sizes the root EBS volume, extra disks become tagged EBS volumes attached to the instance.

## Installation via HarborMaster CLI

Install this drydock into HarborMaster from its GitHub release
(SHA-256-verified) with one command:

```bash
harbormaster drydock install goharbormaster/drydock-ec2
# or by bare name via the plugin index (latest release):
harbormaster drydock install ec2
```

Requires the `drydocks:manage` permission on the HarborMaster server.
Afterwards the plugin appears in the Drydocks view with its connection
settings. Building from source is covered below.

## Prerequisites

1. An IAM user or role with permissions for `ec2:RunInstances`, `ec2:DescribeInstances`, `ec2:DescribeImages`, `ec2:StartInstances`, `ec2:StopInstances`, `ec2:TerminateInstances`, `ec2:CreateVolume`, `ec2:DescribeVolumes`, `ec2:AttachVolume`, `ec2:DetachVolume`, `ec2:DeleteVolume` and `ec2:CreateTags` (via `TagSpecifications`).
2. An AMI with systemd + SSH + containerd (Amazon Linux / Ubuntu cloud images work; nodes get a private IP HarborMaster can reach — see Networking).
3. A VPC subnet for the nodes (one per placement list entry) and, recommended, a dedicated security group (see Networking).
4. A key pair (`keyName`) whose private key matches the cluster SSH config, unless the AMI allows password SSH.

## Connection fields

| Field | Required | Description |
|---|---|---|
| `region` | yes | AWS region, e.g. `us-east-1` |
| `accessKeyId` / `secretAccessKey` | yes | IAM access key credentials |
| `sessionToken` | no | Temporary-credential session token |
| `endpoint` | no | Custom EC2 endpoint URL (empty = AWS; set for LocalStack/testing) |

Authentication is SigV4 signed per request (`ec2` service, the configured region). Prefer a least-privilege IAM user scoped to the target VPC/tags, or an instance profile when HarborMaster itself runs on EC2 (then leave the keys empty and get credentials from IMDS — not supported in v1; static keys only).

## Additional fields

| Field | Default | Description |
|---|---|---|
| `image` | — | Fallback AMI ID when the deploy form sets no template |
| `instanceType` | smallest fitting | Explicit instance type (empty = smallest catalog type fitting the pool CPU/RAM for the AMI architecture) |
| `subnets` (list field) | — | Subnet IDs, one per row — nodes rotate round-robin across them by node number (the subnet picks the AZ) |
| `securityGroupIds` (list field) | VPC default | Security group IDs attached to every node |
| `keyName` | — | EC2 key pair name to inject the SSH public key from |
| `iamInstanceProfile` | — | IAM instance profile name (optional) |
| `publicIp` | off | Assign a public IPv4 address to each node (NetworkInterface spec) |
| `maxConcurrentVMOperations` | `1` | Host-level cap on parallel VM operations |

Per-node fields: `subnet` (per-node subnet override) and `volumeType` + `encrypted` (per-disk EBS settings).

## Plugin settings (Settings → Drydocks)

`operationTimeoutSeconds` (300), `ipLookupTimeoutSeconds` (120), `ipPollIntervalSeconds` (3).

## Networking & security groups

Nodes are addressed by their **primary private IPv4** in the chosen subnet (that's what `GetVMIP` returns — the public IP is deliberately not preferred, so kubeadm/kube-vip addressing stays VPC-internal). HarborMaster must reach the nodes over SSH, and nodes must reach each other. A dedicated security group should allow:

- `22/tcp` from the HarborMaster host's address (SSH provisioning),
- `6443/tcp` and `2379-2380/tcp` between nodes (API server / etcd, control plane),
- `10250/tcp` between nodes (kubelet),
- CNI ports between nodes (`8472/udp` Flannel VXLAN, `4789/udp` Calico VXLAN, `179/tcp` Calico BGP, depending on the CNI),
- `30000-32767/tcp` if NodePort services are used.

Self-referencing rules on the group (same group in/out) cover the node-to-node traffic.

**VIP / load balancer:** there is no floating-IP allocation in v1. kube-vip uses a VIP from the node subnet range, so keep one unused private IP per control-plane subnet, or run kube-vip in ARP mode and accept the VIP on the CP nodes. Assigning a secondary private IP on the CP instance ENI is a possible future enhancement.

## Behavior & limitations

- **CreateVM** resolves the instance type (smallest fitting unless pinned), reads the AMI's root device/architecture, launches with `Name`/`HarborMasterCluster`/`HarborMasterManaged` tags, and polls until `running`. The root volume is sized from the first deploy disk (`gp3` by default, `DeleteOnTermination`); data disks (disk 1+) are tagged EBS volumes attached at `/dev/xvdX` in the instance AZ. Re-running without `force` resumes (starts) the existing instance; `force` terminates it, deletes its data volumes, and recreates.
- **GetVMIP** polls for the instance's private IPv4 (public IPv4 only as fallback).
- **StopVM** issues `StopInstances` and waits for `stopped`; **StartVM** issues `StartInstances`.
- **DeleteVM** terminates the instance and deletes the node's tagged data volumes (also cleans up orphaned volumes when the instance is already gone).
- Instance-type resolution uses the built-in catalog (x86_64 + arm64 families); exotic sizes can be pinned with the `instanceType` field.
- Static credentials only (no IMDS/shared config profile resolution in v1).

## Build & install

Built by `cmd/tools/buildplugins` into `plugins/drydocks/<os>/<arch>/ec2.hdp` (+ this README as `ec2.md`) like every plugin, or upload the binary in the Drydocks view / `harbormaster drydock install`.


## Contributors

<!-- ALL-CONTRIBUTORS-LIST:START - Do not remove or modify this section -->
<!-- prettier-ignore-start -->
<!-- markdownlint-disable -->
<!-- markdownlint-restore -->
<!-- prettier-ignore-end -->

<!-- ALL-CONTRIBUTORS-LIST:END -->

This project follows the [all-contributors](https://github.com/all-contributors/all-contributors) specification. Contributions of any kind welcome!
