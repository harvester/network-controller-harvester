// Package vmgetter provides helper utilities for querying VirtualMachine (VM)
// and VirtualMachineInstance (VMI) objects that reference NetworkAttachmentDefinitions (NADs).
//
// If an external consumer or integration needs to utilize these VM or VMI lookup helpers,
// they should import this specific sub-package:
//
//	import "github.com/harvester/harvester-network-controller/pkg/utils/vmgetter"
//
// Note: Per our investigation across downstream repositories (including harvester/harvester,
// terraform-provider-harvester, and harvester-pcidevices), there are no external consumers
// utilizing these getters at the time being; they are primarily consumed internally by
// network-controller webhook validators.
package vmgetter
