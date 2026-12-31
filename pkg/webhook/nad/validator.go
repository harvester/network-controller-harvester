package nad

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/harvester/webhook/pkg/server/admission"
	cniv1 "github.com/k8snetworkplumbingwg/network-attachment-definition-client/pkg/apis/k8s.cni.cncf.io/v1"
	admissionregv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"

	ctlcniv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/k8s.cni.cncf.io/v1"
	kubeovnnetworkv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/kubeovn.io/v1"
	ctlkubevirtv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/kubevirt.io/v1"
	ctlnetworkv1 "github.com/harvester/harvester-network-controller/pkg/generated/controllers/network.harvesterhci.io/v1beta1"
	"github.com/harvester/harvester-network-controller/pkg/utils"
	"github.com/harvester/harvester-network-controller/pkg/utils/vmgetter"
)

const (
	createErr = "can't create nad %s/%s because %w"
	updateErr = "can't update nad %s/%s because %w"
	deleteErr = "can't delete nad %s/%s because %w"
)

type Validator struct {
	admission.DefaultValidator
	vmCache       ctlkubevirtv1.VirtualMachineCache
	vmiCache      ctlkubevirtv1.VirtualMachineInstanceCache
	cnCache       ctlnetworkv1.ClusterNetworkCache
	vcCache       ctlnetworkv1.VlanConfigCache
	subnetCache   kubeovnnetworkv1.SubnetCache
	subnetEnabled bool
	hncCache      ctlnetworkv1.HostNetworkConfigCache
	nadCache      ctlcniv1.NetworkAttachmentDefinitionCache

	ipFamily utils.IPFamilyPolicy
}

var _ admission.Validator = &Validator{}

func NewNadValidator(vmCache ctlkubevirtv1.VirtualMachineCache, vmiCache ctlkubevirtv1.VirtualMachineInstanceCache, cnCache ctlnetworkv1.ClusterNetworkCache, vcCache ctlnetworkv1.VlanConfigCache, subnetCache kubeovnnetworkv1.SubnetCache, subnetEnabled bool, hncCache ctlnetworkv1.HostNetworkConfigCache, nadCache ctlcniv1.NetworkAttachmentDefinitionCache) *Validator {
	return &Validator{
		vmCache:       vmCache,
		vmiCache:      vmiCache,
		cnCache:       cnCache,
		vcCache:       vcCache,
		subnetCache:   subnetCache,
		subnetEnabled: subnetEnabled,
		hncCache:      hncCache,
		nadCache:      nadCache,
		ipFamily:      utils.GetIPFamilyPolicy(),
	}
}

func (v *Validator) Create(_ *admission.Request, newObj runtime.Object) error {
	nad := newObj.(*cniv1.NetworkAttachmentDefinition)

	conf, err := utils.DecodeNadConfigToNetConf(nad)
	if err != nil {
		return fmt.Errorf(createErr, nad.Namespace, nad.Name, err)
	}

	if err := v.checkVlanOverlapWithSN(nad, conf); err != nil {
		return fmt.Errorf(createErr, nad.Namespace, nad.Name, err)
	}

	//allow overlay nad creation only if subnet crd/kubeovn is enabled
	if conf.IsKubeOVNCNI() {
		if !v.subnetEnabled {
			return fmt.Errorf(createErr, nad.Namespace, nad.Name, fmt.Errorf("kubeovn is not yet enabled"))
		}
	}

	if err := v.checkNadConfig(conf, nad); err != nil {
		return fmt.Errorf(createErr, nad.Namespace, nad.Name, err)
	}

	if err := v.checkRoute(nad.Annotations[utils.KeyNetworkRoute]); err != nil {
		return fmt.Errorf(createErr, nad.Namespace, nad.Name, err)
	}

	return nil
}

func (v *Validator) Update(_ *admission.Request, oldObj, newObj runtime.Object) error {
	newNad := newObj.(*cniv1.NetworkAttachmentDefinition)
	oldNad := oldObj.(*cniv1.NetworkAttachmentDefinition)

	// ignore the update if the resource is being deleted
	if newNad.DeletionTimestamp != nil {
		return nil
	}

	newConf, err := utils.DecodeNadConfigToNetConf(newNad)
	if err != nil {
		return fmt.Errorf(updateErr, newNad.Namespace, newNad.Name, err)
	}
	oldConf, err := utils.DecodeNadConfigToNetConf(oldNad)
	if err != nil {
		return fmt.Errorf(updateErr, oldNad.Namespace, oldNad.Name, err)
	}

	if err := v.checkRoute(newNad.Annotations[utils.KeyNetworkRoute]); err != nil {
		return fmt.Errorf(updateErr, newNad.Namespace, newNad.Name, err)
	}

	// skip the following check if the config is not changed
	if reflect.DeepEqual(newConf, oldConf) {
		return nil
	}

	if err := v.checkVlanOverlapWithSN(newNad, newConf); err != nil {
		return fmt.Errorf(updateErr, newNad.Namespace, newNad.Name, err)
	}

	if err := v.checkNadTypes(oldConf, newConf); err != nil {
		return fmt.Errorf(updateErr, newNad.Namespace, newNad.Name, err)
	}

	if err := v.checkNadConfigBridgeName(oldConf, newConf); err != nil {
		return fmt.Errorf(updateErr, newNad.Namespace, newNad.Name, err)
	}

	if err := v.checkNadConfig(newConf, newNad); err != nil {
		return fmt.Errorf(updateErr, newNad.Namespace, newNad.Name, err)
	}

	if err := v.checkVmi(newNad); err != nil {
		return fmt.Errorf(updateErr, newNad.Namespace, newNad.Name, err)
	}

	// system network nad's params can't be changed, the only way is to clear & set the network
	// then all related PODs will be replaced with new nad
	if err := v.checkSystemNetwork(newNad); err != nil {
		return fmt.Errorf(updateErr, newNad.Namespace, newNad.Name, err)
	}

	return nil
}

func (v *Validator) Delete(_ *admission.Request, oldObj runtime.Object) error {
	nad, ok := oldObj.(*cniv1.NetworkAttachmentDefinition)
	if !ok || nad == nil {
		return nil
	}

	nadConf, err := utils.DecodeNadConfigToNetConf(nad)
	if err != nil {
		return fmt.Errorf(updateErr, nad.Namespace, nad.Name, err)
	}

	// do not delete nad when a subnet is using it
	// This will also make sure nad is not deleted when VMIs,VMs are using it
	if nadConf.IsKubeOVNCNI() {
		//allow deletion of overlay nad even if kubeovn is not enabled.
		if !v.subnetEnabled {
			return nil
		}
		return v.checkSubnetsUsingNAD(nad)
	}

	if err := v.checkVmi(nad); err != nil {
		return fmt.Errorf(deleteErr, nad.Namespace, nad.Name, err)
	}

	// when nad is deleted, all VMs should remove the related networks&interfaces to avoid dangling
	if err := v.checkVM(nad); err != nil {
		return fmt.Errorf(deleteErr, nad.Namespace, nad.Name, err)
	}

	// check if any overlay vms exist on the cluster network used by the nad as underlay
	if err := v.checkOverlayVMsUsingClusterNetwork(nad, nadConf.GetVlanID()); err != nil {
		return fmt.Errorf(deleteErr, nad.Namespace, nad.Name, err)
	}

	return nil
}

func (v *Validator) checkSubnetsUsingNAD(nad *cniv1.NetworkAttachmentDefinition) error {
	subnets, err := v.subnetCache.List(labels.Everything())
	if err != nil {
		return fmt.Errorf("failed to retrieve subnets err=%v", err)
	}

	provider, err := utils.GetProviderFromNad(nad.Name, nad.Namespace)
	if err != nil {
		return err
	}

	for _, subnet := range subnets {
		if subnet.Spec.Provider == provider {
			return fmt.Errorf("subnet %s is still using the nad %s %s", subnet.Name, nad.Name, nad.Namespace)
		}
	}

	return nil
}

func (v *Validator) checkNadConfig(nadConf *utils.NetConf, nad *cniv1.NetworkAttachmentDefinition) error {
	if nadConf == nil {
		return fmt.Errorf("config is empty")
	}

	clusterNetwork := utils.GetNadLabel(nad, utils.KeyClusterNetworkLabel)

	//skip bridge config validation for type kube-ovn
	if nadConf.IsKubeOVNCNI() {
		nadName, nadNamespace, err := utils.GetNadNameFromProvider(nadConf.Provider)
		if err != nil {
			return err
		}

		if nad.Name != nadName || nad.Namespace != nadNamespace {
			return fmt.Errorf("invalid provider name %s %s for nad %s %s", nadName, nadNamespace, nad.Name, nad.Namespace)
		}

		return nil
	}

	// checks untag, tag, trunk
	if _, err := nadConf.IsVlanConfigValid(); err != nil {
		return err
	}

	// check and get the bridge name
	cnName, err := utils.GetBridgeNamePrefix(nadConf.BrName)
	if err != nil {
		return err
	}

	// if there is clusterNetwork label, then check if it matchs the bridge name
	if clusterNetwork != "" && cnName != clusterNetwork {
		return fmt.Errorf("the nad label %s does not match bridge name %s", clusterNetwork, cnName)
	}

	// check if clusternetwork exists
	cn, err := v.cnCache.Get(cnName)
	if err != nil {
		return fmt.Errorf("nad refers to a none-existing cluster network %s or error %w", cnName, err)
	}

	// a cluster network with isolated uplinks (switchless mesh) only reaches direct neighbours and relays nothing,
	// so it is reserved for the system networks (storage, RWX, VM migration) that are built for it
	if !utils.IsAllowedOnIsolatedClusterNetwork(nad) {
		isolated, err := utils.IsIsolatedClusterNetwork(cnName, v.vcCache)
		if err != nil {
			return err
		}
		if isolated {
			return fmt.Errorf("cluster network %s uses isolated uplinks (switchless mesh) and only carries the storage, RWX and VM migration networks", cnName)
		}
	}

	// for new NAD, the mutator patchs the MTU
	// for updated NAD, the MTU should keep same with cluster network
	targetMTU := utils.DefaultMTU
	getMtu := false

	// get MTU from clusternetwork
	if mtuStr, ok := cn.Annotations[utils.KeyUplinkMTU]; ok {
		mtu, err := utils.GetMTUFromString(mtuStr)
		if err != nil {
			return fmt.Errorf("nad's host cluster network %v has invalid MTU annotation %v/%v %w", cn.Name, utils.KeyUplinkMTU, mtuStr, err)
		}
		if mtu != 0 {
			targetMTU = mtu
		}
		getMtu = true
	}

	// get MTU value from vlanconfig for non mgmt cluster networks.
	// MTUs present in mgmt vlanconfig are used only by controller for displaying the values to user in UI and MTU values for nad
	// should be derived only based on `KeyUplinkMTU` annotation on mgmt cluster network. So, we skip the vlanconfig check for mgmt cluster network.
	if !getMtu && !utils.IsManagementClusterNetwork(cnName) {
		vcs, err := v.vcCache.List(labels.Set(map[string]string{
			utils.KeyClusterNetworkLabel: cnName,
		}).AsSelector())
		if err != nil {
			return err
		}

		// if there is no vlanconfig, use default; in other case, use the first one
		if len(vcs) != 0 {
			mtu := utils.GetMTUFromVlanConfig(vcs[0])
			if utils.IsValidMTU(mtu) && mtu != 0 {
				targetMTU = mtu
			}
		}
	}

	if !utils.AreEqualMTUs(targetMTU, nadConf.MTU) {
		return fmt.Errorf("nad MTU %v does not match cluster network MTU %v", nadConf.MTU, targetMTU)
	}

	return nil
}

func (v *Validator) checkNadTypes(oldNC, newNC *utils.NetConf) error {
	if oldNC == nil {
		return fmt.Errorf("old nad config is empty")
	}

	if newNC == nil {
		return fmt.Errorf("new nad config is empty")
	}

	//nad cannot be changed from bridge to ovn and vice-versa
	if oldNC.Type != newNC.Type {
		return fmt.Errorf("nad cannot be updated from network type %s to network type %s", oldNC.Type, newNC.Type)
	}

	return nil
}

// BrName can't be changed
func (v *Validator) checkNadConfigBridgeName(oldNC, newNC *utils.NetConf) error {
	if oldNC == nil {
		return fmt.Errorf("old nad config is empty")
	}

	if newNC == nil {
		return fmt.Errorf("new nad config is empty")
	}

	if oldNC.BrName != newNC.BrName {
		return fmt.Errorf("nad bridge name can't be changed from %v to %v", oldNC.BrName, newNC.BrName)
	}

	return nil
}

func (v *Validator) checkRoute(config string) error {
	_, err := utils.NewLayer3NetworkConf(config)
	return err
}

func (v *Validator) checkVmi(nad *cniv1.NetworkAttachmentDefinition) error {
	vmiGetter := vmgetter.NewVmiGetter(v.vmiCache)
	// get all, no filter
	if vmiStrList, err := vmiGetter.VmiNamesWhoUseNad(nad, false, nil); err != nil {
		return err
	} else if len(vmiStrList) > 0 {
		return fmt.Errorf("it's still used by VM(s) %s which must be stopped at first", strings.Join(vmiStrList, ", "))
	}

	return nil
}

func (v *Validator) checkVM(nad *cniv1.NetworkAttachmentDefinition) error {
	vmGetter := vmgetter.NewVMGetter(v.vmCache)

	if vmStrList, err := vmGetter.VMNamesWhoUseNad(nad); err != nil {
		return err
	} else if len(vmStrList) > 0 {
		return fmt.Errorf("it's still used by VM(s) %s which must remove the related networks and interfaces", strings.Join(vmStrList, ", "))
	}

	return nil
}

func (v *Validator) checkSystemNetwork(nad *cniv1.NetworkAttachmentDefinition) error {
	if utils.IsSystemNetworkNad(nad) {
		return fmt.Errorf("system network nad's params can't be changed")
	}

	return nil
}

// check if any vm exists for overlay nads (irrespective of clusternetwork)
func (v *Validator) checkifVMExistsForOverlayNADs() (err error) {
	// check if nad exists
	var nadList []*cniv1.NetworkAttachmentDefinition
	nadGetter := utils.NewNadGetter(v.nadCache)
	if nadList, err = nadGetter.ListAllNads(); err != nil {
		return fmt.Errorf("nad does not exist err %w", err)
	}

	for _, nad := range nadList {
		if utils.IsOverlayNad(nad) {
			if err := v.checkVM(nad); err != nil {
				return err
			}
		}
	}

	return nil
}

// check if any overlay vm exists for the cluster network used by the nad as underlay
func (v *Validator) checkOverlayVMsUsingClusterNetwork(nad *cniv1.NetworkAttachmentDefinition, vlanID int) error {
	//vlanid 0 means it's not used as underlay, so skip the check
	if vlanID == 0 {
		return nil
	}

	clusterNetwork := utils.GetNadLabel(nad, utils.KeyClusterNetworkLabel)

	hostnetworkconfigs, err := v.hncCache.List(labels.Everything())
	if err != nil {
		return err
	}

	for _, hostnetworkconfig := range hostnetworkconfigs {
		if hostnetworkconfig.Spec.ClusterNetwork != clusterNetwork {
			continue
		}

		if hostnetworkconfig.DeletionTimestamp != nil {
			continue
		}

		if hostnetworkconfig.Spec.Underlay && int(hostnetworkconfig.Spec.VlanID) == vlanID {
			if err := v.checkifVMExistsForOverlayNADs(); err != nil {
				return fmt.Errorf("hostnetworkconfig %s is using nad %s vid %d as underlay on cluster network %s, %w", hostnetworkconfig.Name, nad.Name, vlanID, clusterNetwork, err)
			}
		}
	}

	return nil
}

func (v *Validator) checkVlanOverlapWithSN(nad *cniv1.NetworkAttachmentDefinition, nadConf *utils.NetConf) error {
	//check only for vlan nad with type bridge CNI
	if utils.IsSystemNetworkNad(nad) || nadConf.IsKubeOVNCNI() {
		return nil
	}

	snNads, err := v.nadCache.List("", labels.Set(map[string]string{
		utils.ExclusiveVlanStorageNetworkLabel: "true",
	}).AsSelector())
	if err != nil {
		return fmt.Errorf("failed to list storage network nads with exclusive vlan enabled, err %w", err)
	}

	if len(snNads) == 0 {
		return nil
	}

	snNadConf, decodeErr := utils.DecodeNadConfigToNetConf(snNads[0])
	if decodeErr != nil {
		return fmt.Errorf("failed to decode storage network nad %s/%s config, err %w", snNads[0].Namespace, snNads[0].Name, decodeErr)
	}
	if utils.IsVlanOverlapping(nadConf, snNadConf) {
		return fmt.Errorf("vlan %d is exclusively reserved for storage network", snNadConf.GetVlanID())
	}

	return nil
}

func (v *Validator) Resource() admission.Resource {
	return admission.Resource{
		Names:      []string{"network-attachment-definitions"},
		Scope:      admissionregv1.NamespacedScope,
		APIGroup:   cniv1.SchemeGroupVersion.Group,
		APIVersion: cniv1.SchemeGroupVersion.Version,
		ObjectType: &cniv1.NetworkAttachmentDefinition{},
		OperationTypes: []admissionregv1.OperationType{
			admissionregv1.Create,
			admissionregv1.Update,
			admissionregv1.Delete,
		},
	}
}
