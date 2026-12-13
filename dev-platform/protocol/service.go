// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package protocol

import (
	"net/url"
)

// ServiceKind names what a service stands in for. A namespace runs at most one service of each kind.
type ServiceKind string

// ServiceDNS is the namespace's DNS server: its resolver, and the server of its .internal zones.
const ServiceDNS ServiceKind = "dns"

// ServiceKinds are every kind of service the engine runs.
var ServiceKinds = []ServiceKind{ServiceDNS}

// MaxZoneName is the longest a zone's name may be.
const MaxZoneName = 253

// TSIGAlgorithm is the algorithm of a DNS service's TSIG key.
const TSIGAlgorithm = "hmac-sha256"

// ServiceState is the state of a service's unit now. A client accepts a state it does not know.
type ServiceState string

const (
	ServiceRunning  ServiceState = "running"
	ServiceStarting ServiceState = "starting"
	ServiceStopping ServiceState = "stopping"
	ServiceStopped  ServiceState = "stopped"
	ServiceFailed   ServiceState = "failed"
)

// TSIGKey is the key a DNS service accepts dynamic updates signed with.
type TSIGKey struct {
	Name      string `json:"name"`
	Algorithm string `json:"algorithm"`
	// Secret is the key's base64 secret; only GET of one service carries it.
	Secret string `json:"secret,omitempty"`
}

// Service is a service of a namespace, run as a container in a unit of the user's systemd session.
type Service struct {
	Namespace string       `json:"namespace"`
	Kind      ServiceKind  `json:"kind"`
	State     ServiceState `json:"state"`
	Unit      string       `json:"unit"`
	// Files is the folder of the service's files.
	Files string `json:"files"`
	// Image is the container image, pinned by digest.
	Image string `json:"image"`
	// Address is where the service listens: the namespace's first gateway and a high port.
	Address string `json:"address"`
	// Zones are the DNS service's zones, by name.
	Zones []string `json:"zones,omitempty"`
	// Key is the DNS service's TSIG key.
	Key *TSIGKey `json:"key,omitempty"`
}

// ServiceList is the answer to GET /v1/services.
type ServiceList struct {
	Services []Service `json:"services"`
}

// ZoneList is the answer to GET /v1/namespaces/{name}/zones.
type ZoneList struct {
	Zones []string `json:"zones"`
}

// ServicesPath is the path of every service; ?namespace= keeps one namespace's.
const ServicesPath = "/v1/services"

// ServicePath is the path of a namespace's service of a kind.
func ServicePath(namespace string, kind ServiceKind) string {
	return NamespacePath(namespace) + "/services/" + url.PathEscape(string(kind))
}

// ServiceStartPath is the path that starts a service, recording it first when it is missing.
func ServiceStartPath(namespace string, kind ServiceKind) string {
	return ServicePath(namespace, kind) + "/start"
}

// ServiceStopPath is the path that stops a service.
func ServiceStopPath(namespace string, kind ServiceKind) string {
	return ServicePath(namespace, kind) + "/stop"
}

// ZonesPath is the path of a namespace's zones.
func ZonesPath(namespace string) string {
	return NamespacePath(namespace) + "/zones"
}

// ZonePath is the path of one of a namespace's zones.
func ZonePath(namespace, zone string) string {
	return ZonesPath(namespace) + "/" + url.PathEscape(zone)
}
