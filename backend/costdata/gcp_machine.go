package costdata

import (
	"fmt"
	"regexp"
	"strconv"
)

// gcpCharge is one thing a machine type bills by the hour: a quantity of
// vCPUs, GiB, or instances at the rate of a catalog resource such as "N2 Core".
type gcpCharge struct {
	resource string
	quantity float64
}

// gcpSeries is how Compute Engine bills a machine series: vCPUs and memory at
// the series' own rates.
type gcpSeries struct {
	// resource names the catalog's "<resource> Core" and "<resource> Ram".
	resource string
	// memoryPerVCPU is each predefined class's GiB per vCPU.
	memoryPerVCPU map[string]float64
	// custom names the custom-type rates; "" when the series has none.
	custom string
	// extendedFrom is the custom memory per vCPU billed at the custom rate;
	// memory above it bills at the extended rate. 0: no extended memory.
	extendedFrom float64
}

var (
	gcpGeneralClasses  = map[string]float64{"standard": 4, "highmem": 8, "highcpu": 1}
	gcpBalancedClasses = map[string]float64{"standard": 4, "highmem": 8, "highcpu": 2}
	gcpStandardClass   = map[string]float64{"standard": 4}
)

// gcpMachineSeries are the series GKE Standard runs without GPUs or bundled
// Local SSD, from Compute Engine's machine family docs; their rates reproduce
// Google's published prices.
var gcpMachineSeries = map[string]gcpSeries{
	"e2":  {resource: "E2", memoryPerVCPU: gcpGeneralClasses, custom: "E2 Custom"},
	"n1":  {resource: "N1 Predefined", memoryPerVCPU: map[string]float64{"standard": 3.75, "highmem": 6.5, "highcpu": 0.9}, custom: "Custom", extendedFrom: 6.5},
	"n2":  {resource: "N2", memoryPerVCPU: gcpGeneralClasses, custom: "N2 Custom", extendedFrom: 8},
	"n2d": {resource: "N2D AMD", memoryPerVCPU: gcpGeneralClasses, custom: "N2D AMD Custom", extendedFrom: 8},
	"n4":  {resource: "N4", memoryPerVCPU: gcpBalancedClasses, custom: "N4 Custom", extendedFrom: 8},
	"n4d": {resource: "N4D", memoryPerVCPU: gcpBalancedClasses, custom: "N4D Custom", extendedFrom: 8},
	"n4a": {resource: "N4A", memoryPerVCPU: gcpBalancedClasses, custom: "N4A Custom", extendedFrom: 8},
	"c2":  {resource: "Compute optimized", memoryPerVCPU: gcpStandardClass},
	"c2d": {resource: "C2D AMD", memoryPerVCPU: gcpBalancedClasses},
	"c3":  {resource: "C3", memoryPerVCPU: gcpBalancedClasses},
	"c3d": {resource: "C3D", memoryPerVCPU: gcpBalancedClasses},
	"c4":  {resource: "C4", memoryPerVCPU: map[string]float64{"standard": 3.75, "highmem": 7.75, "highcpu": 2}},
	"c4a": {resource: "C4A Arm", memoryPerVCPU: gcpBalancedClasses},
	"c4d": {resource: "C4D", memoryPerVCPU: map[string]float64{"standard": 3.875, "highmem": 7.875, "highcpu": 1.875}},
	"t2d": {resource: "T2D AMD", memoryPerVCPU: gcpStandardClass},
	"t2a": {resource: "T2A Arm", memoryPerVCPU: gcpStandardClass},
	"h3":  {resource: "H3", memoryPerVCPU: gcpStandardClass},
}

// gcpMachineMemoryGiB are the predefined types whose memory is not their
// class's GiB per vCPU times their vCPUs.
var gcpMachineMemoryGiB = map[string]float64{
	"n2-highmem-128": 864,
	"c4-standard-2":  7, "c4-highmem-2": 15,
	"c4d-standard-2": 7, "c4d-standard-4": 15,
	"c4d-highmem-2": 15, "c4d-highmem-4": 31,
	"c4d-highcpu-2": 3, "c4d-highcpu-4": 7,
}

// gcpSharedCoreCharges are the shared-core types: E2's bill a fraction of a
// vCPU, and N1's f1-micro and g1-small bill one instance each.
var gcpSharedCoreCharges = map[string][]gcpCharge{
	"e2-micro":  gcpVMCharges("E2", 0.25, 1),
	"e2-small":  gcpVMCharges("E2", 0.5, 2),
	"e2-medium": gcpVMCharges("E2", 1, 4),
	"f1-micro":  {{resource: "Micro with burstable CPU", quantity: 1}},
	"g1-small":  {{resource: "Small with 1 VCPU", quantity: 1}},
}

var (
	gcpPredefinedType = regexp.MustCompile(`^([a-z0-9]+)-(standard|highmem|highcpu)-([0-9]+)$`)
	// gcpCustomType is SERIES-custom-VCPUS-MEMORY_MB, with -ext for extended
	// memory; N1 custom types have no series.
	gcpCustomType = regexp.MustCompile(`^(?:([a-z0-9]+)-)?custom-([0-9]+)-([0-9]+)(-ext)?$`)
)

// gcpMachineCharges is what a machine type bills by the hour.
func gcpMachineCharges(machineType string) ([]gcpCharge, error) {
	if charges, ok := gcpSharedCoreCharges[machineType]; ok {
		return charges, nil
	}
	if match := gcpPredefinedType.FindStringSubmatch(machineType); match != nil {
		return gcpPredefinedCharges(machineType, match[1], match[2], match[3])
	}
	if match := gcpCustomType.FindStringSubmatch(machineType); match != nil {
		return gcpCustomCharges(machineType, match[1], match[2], match[3], match[4] != "")
	}
	return nil, unpricedGCPMachine(machineType)
}

func gcpPredefinedCharges(machineType, seriesName, class, vcpuCount string) ([]gcpCharge, error) {
	series, known := gcpMachineSeries[seriesName]
	perVCPU, hasClass := series.memoryPerVCPU[class]
	vcpus, counted := gcpCount(vcpuCount)
	if !known || !hasClass || !counted {
		return nil, unpricedGCPMachine(machineType)
	}
	memory, listed := gcpMachineMemoryGiB[machineType]
	if !listed {
		memory = perVCPU * vcpus
	}
	return gcpVMCharges(series.resource, vcpus, memory), nil
}

// gcpCustomCharges bills a custom type's memory up to its series' maximum per
// vCPU at the custom rate and any memory above it at the extended rate.
func gcpCustomCharges(machineType, seriesName, vcpuCount, megabytes string, extended bool) ([]gcpCharge, error) {
	if seriesName == "" {
		seriesName = "n1"
	}
	series, known := gcpMachineSeries[seriesName]
	vcpus, counted := gcpCount(vcpuCount)
	memoryMB, sized := gcpCount(megabytes)
	if !known || series.custom == "" || !counted || !sized || (extended && series.extendedFrom == 0) {
		return nil, unpricedGCPMachine(machineType)
	}
	memory := memoryMB / 1024
	base := memory
	if series.extendedFrom > 0 {
		base = min(memory, series.extendedFrom*vcpus)
	}
	charges := gcpVMCharges(series.custom, vcpus, base)
	if memory > base {
		charges = append(charges, gcpCharge{resource: series.custom + " Extended Ram", quantity: memory - base})
	}
	return charges, nil
}

// gcpVMCharges bills vCPUs and GiB of memory at a resource's Core and Ram
// rates, the names the catalog's SKU descriptions give them.
func gcpVMCharges(resource string, vcpus, memoryGiB float64) []gcpCharge {
	return []gcpCharge{{resource: resource + " Core", quantity: vcpus}, {resource: resource + " Ram", quantity: memoryGiB}}
}

// gcpCount reads a positive count from a machine type name.
func gcpCount(text string) (float64, bool) {
	count, err := strconv.Atoi(text)
	return float64(count), err == nil && count > 0 && count <= 1<<24
}

func unpricedGCPMachine(machineType string) error {
	return fmt.Errorf("%w: %q is not a Compute Engine machine type with list prices here", ErrRateMissing, machineType)
}
