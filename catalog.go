package main

import (
	"fmt"
	"sort"
	"strings"
)

// instanceTypeSpec is one catalog entry: architecture ("x86_64" or
// "arm64" as reported by DescribeImages), vCPU count and memory.
type instanceTypeSpec struct {
	Name   string
	Arch   string
	VCPU   int
	MemMiB int
}

var instanceTypeCatalog = []instanceTypeSpec{
	// x86_64 — burstable
	{"t3.micro", "x86_64", 1, 1024},
	{"t3.small", "x86_64", 2, 2048},
	{"t3.medium", "x86_64", 2, 4096},
	{"t3.large", "x86_64", 2, 8192},
	{"t3.xlarge", "x86_64", 4, 16384},
	{"t3.2xlarge", "x86_64", 8, 32768},
	{"t3a.micro", "x86_64", 1, 1024},
	{"t3a.small", "x86_64", 2, 2048},
	{"t3a.medium", "x86_64", 2, 4096},
	{"t3a.large", "x86_64", 2, 8192},
	{"t3a.xlarge", "x86_64", 4, 16384},
	{"t3a.2xlarge", "x86_64", 8, 32768},
	// x86_64 — general purpose
	{"m5.large", "x86_64", 2, 8192},
	{"m5.xlarge", "x86_64", 4, 16384},
	{"m5.2xlarge", "x86_64", 8, 32768},
	{"m5.4xlarge", "x86_64", 16, 65536},
	{"m6i.large", "x86_64", 2, 8192},
	{"m6i.xlarge", "x86_64", 4, 16384},
	{"m6i.2xlarge", "x86_64", 8, 32768},
	{"m6i.4xlarge", "x86_64", 16, 65536},
	{"m6a.large", "x86_64", 2, 8192},
	{"m6a.xlarge", "x86_64", 4, 16384},
	{"m6a.2xlarge", "x86_64", 8, 32768},
	// x86_64 — compute optimized
	{"c5.large", "x86_64", 2, 4096},
	{"c5.xlarge", "x86_64", 4, 8192},
	{"c5.2xlarge", "x86_64", 8, 16384},
	{"c5.4xlarge", "x86_64", 16, 32768},
	{"c6i.large", "x86_64", 2, 4096},
	{"c6i.xlarge", "x86_64", 4, 8192},
	{"c6i.2xlarge", "x86_64", 8, 16384},
	{"c6i.4xlarge", "x86_64", 16, 32768},
	// x86_64 — memory optimized
	{"r5.large", "x86_64", 2, 16384},
	{"r5.xlarge", "x86_64", 4, 32768},
	{"r5.2xlarge", "x86_64", 8, 65536},
	{"r6i.large", "x86_64", 2, 16384},
	{"r6i.xlarge", "x86_64", 4, 32768},
	{"r6i.2xlarge", "x86_64", 8, 65536},
	// arm64 — burstable
	{"t4g.micro", "arm64", 1, 1024},
	{"t4g.small", "arm64", 2, 2048},
	{"t4g.medium", "arm64", 2, 4096},
	{"t4g.large", "arm64", 2, 8192},
	{"t4g.xlarge", "arm64", 4, 16384},
	// arm64 — general purpose
	{"m6g.large", "arm64", 2, 8192},
	{"m6g.xlarge", "arm64", 4, 16384},
	{"m6g.2xlarge", "arm64", 8, 32768},
	{"m6g.4xlarge", "arm64", 16, 65536},
	// arm64 — compute optimized
	{"c7g.large", "arm64", 2, 4096},
	{"c7g.xlarge", "arm64", 4, 8192},
	{"c7g.2xlarge", "arm64", 8, 16384},
	{"c7g.4xlarge", "arm64", 16, 32768},
	// arm64 — memory optimized
	{"r6g.large", "arm64", 2, 16384},
	{"r6g.xlarge", "arm64", 4, 32768},
	{"r6g.2xlarge", "arm64", 8, 65536},
}

// resolveInstanceType picks the instance type for a pool: an explicit
// override wins; otherwise the smallest catalog type of the AMI's
// architecture fitting the requested CPU/RAM.
func resolveInstanceType(arch string, cpu, ramMB int, override string) (string, error) {
	if t := strings.TrimSpace(override); t != "" {
		return t, nil
	}
	arch = strings.TrimSpace(arch)
	if arch == "" {
		arch = "x86_64"
	}
	var fits []instanceTypeSpec
	for _, it := range instanceTypeCatalog {
		if it.Arch == arch && it.VCPU >= cpu && it.MemMiB >= ramMB {
			fits = append(fits, it)
		}
	}
	if len(fits) == 0 {
		return "", fmt.Errorf("no %s instance type fits %d CPU / %d MiB RAM in the built-in catalog; set the instanceType additional field explicitly", arch, cpu, ramMB)
	}
	sort.SliceStable(fits, func(i, j int) bool {
		if fits[i].VCPU != fits[j].VCPU {
			return fits[i].VCPU < fits[j].VCPU
		}
		return fits[i].MemMiB < fits[j].MemMiB
	})
	return fits[0].Name, nil
}
