Harvester Network Controller
========
[![Build Status](https://github.com/harvester/network-controller-harvester/actions/workflows/main.yml/badge.svg)](https://github.com/harvester/network-controller-harvester/actions/workflows/main.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/harvester/network-controller-harvester)](https://goreportcard.com/report/github.com/harvester/network-controller-harvester)
[![Releases](https://img.shields.io/github/release/harvester/network-controller-harvester/all.svg)](https://github.com/harvester/network-controller-harvester/releases)

A network controller helps to manage the host network configuration of the [Harvester](https://github.com/harvester/harvester) cluster.

## How to Deploy
```
$ helm repo add harvester https://charts.harvesterhci.io
$ helm repo update
$ kubectl apply -f https://raw.githubusercontent.com/harvester/network-controller-harvester/master/manifests/dependency_crds
$ helm install harvester-network-controller harvester/harvester-network-controller
```
:::

Note: The `network-controller-harvester` assumes that it is running in Harvester clusters. The best practice is to [install](https://docs.harvesterhci.io/v1.6/install/index) a Harvester cluster, it rolls out everything automatically.

:::

## How to Contribute

General guide is on [Harvester Developer Guide](https://github.com/harvester/harvester/blob/master/DEVELOPER_GUIDE.md).

### Build

1. Run `make ci` on the source code

```
/go/src/github.com/harvester/network-controller-harvester$ make ci
```

1. A successful run will generate following container images.

```
REPOSITORY                                                                                           TAG                                         IMAGE ID       CREATED         SIZE
rancher/harvester-network-webhook                                                                    98a14e2b-amd64                              a71dc03c7968   41 hours ago    118MB
rancher/harvester-network-helper                                                                     98a14e2b-amd64                              1b64c83eb940   41 hours ago    102MB
rancher/harvester-network-controller                                                                 98a14e2b-amd64                              b5c8d3f6364e   41 hours ago    204MB
```

1. Push or upload the new images to the running cluster, replace them to the deployments and test your change.

### Add new CRDs

Run `make generate` to generate related codes.

```
/go/src/github.com/harvester/network-controller-harvester$ make generate
```

### Host network interface tests

`scripts/test-host-network` runs the HostNetworkConfig interface tests in disposable
network namespaces. It needs Go and `unshare` with unprivileged user namespaces; it
does not need root and does not touch the host's network.

A HostNetworkConfig on VLAN 0 (untagged) or VLAN 1 puts its addresses on the cluster
network bridge itself (e.g. `cn-br`) instead of creating `cn-br.1`; only one of the two
may exist per cluster network. The bridge's own port carries VLAN 1 as
`PVID Egress Untagged`, so native VLAN 1 frames reach the host untagged on the bridge
and never on an 802.1Q subinterface. Other VLANs keep using `<bridge>.<vid>`.
On any HNC interface, the agent only ever removes addresses it placed there itself (or
recorded in the HNC status), so RWX VIPs that kube-vip adds to the same interface and host
addresses on the bridge survive reconciles and IP changes. It refuses VLAN 1
when the bridge already holds host addresses at setup time (e.g. `mgmt-br` with the
management IP in an untagged install), and any VLAN whose interface is the node's
management interface. Use `utils.GetClusterNetworkHostDevice` to get the interface name.

The agent detects the management interface (`mgmt-br` or `mgmt-br.<vid>`) from the
node IP (`alpha.kubernetes.io/provided-node-ip`), or from the default route if that
annotation is missing, and records it on the `mgmt` ClusterNetwork as the
`network.harvesterhci.io/mgmt-interface` annotation. The management VLAN is the same
on every node: the first agent writes the annotation, the others only verify it, and
it is never overwritten. The HostNetworkConfig webhook uses it to reject an HNC on the
management VLAN of `mgmt` (VLAN 0 or 1 for an untagged install). The agent needs `update`
on `clusternetworks` to write it; without the annotation the webhook allows the HNC and
the agent refuses it on the node instead.

### Chart

The chart definition is managed on a central repo `https://github.com/harvester/charts`. Changes need to be sent to it.

https://github.com/harvester/charts/tree/master/charts/harvester-network-controller

For more information, see [Chart README](https://github.com/harvester/charts/blob/master/README.md).

## License
Copyright (c) 2025 [SUSE, LLC.](https://www.suse.com/)

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

[http://www.apache.org/licenses/LICENSE-2.0](http://www.apache.org/licenses/LICENSE-2.0)

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
