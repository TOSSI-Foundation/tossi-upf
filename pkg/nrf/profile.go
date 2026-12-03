// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nrf

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
)

// statusRegistered is the NFStatus and NFServiceStatus REGISTERED.
const statusRegistered = "REGISTERED"

// The parts of the TS 29.510 NFProfile that a UPF registers. Attribute names follow the Rel-18
// YAML (TS29510_Nnrf_NFManagement.yaml).

type nfProfile struct {
	NfInstanceID   string               `json:"nfInstanceId"`
	NfType         string               `json:"nfType"`
	NfStatus       string               `json:"nfStatus"`
	HeartBeatTimer int32                `json:"heartBeatTimer,omitempty"`
	PlmnList       []Plmn               `json:"plmnList,omitempty"`
	SNssais        []Snssai             `json:"sNssais,omitempty"`
	Fqdn           string               `json:"fqdn,omitempty"`
	Ipv4Addresses  []string             `json:"ipv4Addresses,omitempty"`
	UpfInfo        upfInfo              `json:"upfInfo"`
	NfServiceList  map[string]nfService `json:"nfServiceList,omitempty"`
}

// Service is an SBI service the UPF offers (e.g. nupf-ee), at its API root.
type Service struct {
	Name, APIRoot, APIFullVersion string
}

type nfService struct {
	ServiceInstanceID string       `json:"serviceInstanceId"`
	ServiceName       string       `json:"serviceName"`
	Versions          []nfVersion  `json:"versions"`
	Scheme            string       `json:"scheme"`
	NfServiceStatus   string       `json:"nfServiceStatus"`
	Fqdn              string       `json:"fqdn,omitempty"`
	IPEndPoints       []ipEndPoint `json:"ipEndPoints,omitempty"`
}

type nfVersion struct {
	APIVersionInURI string `json:"apiVersionInUri"`
	APIFullVersion  string `json:"apiFullVersion"`
}

type ipEndPoint struct {
	Ipv4Address string `json:"ipv4Address,omitempty"`
	Port        int    `json:"port,omitempty"`
}

// nfServiceOf turns a Service into its NFService: scheme, host (FQDN or IPv4 address) and port
// from its API root, version v1.
func nfServiceOf(s Service) (nfService, error) {
	u, err := url.Parse(s.APIRoot)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || (u.Path != "" && u.Path != "/") {
		return nfService{}, fmt.Errorf("service %s: API root %q must be scheme://host[:port]", s.Name, s.APIRoot)
	}
	svc := nfService{
		ServiceInstanceID: s.Name, ServiceName: s.Name, Scheme: u.Scheme, NfServiceStatus: statusRegistered,
		Versions: []nfVersion{{APIVersionInURI: "v1", APIFullVersion: s.APIFullVersion}},
	}
	ep := ipEndPoint{}
	if ip := net.ParseIP(u.Hostname()).To4(); ip != nil {
		ep.Ipv4Address = ip.String()
	} else {
		svc.Fqdn = u.Hostname()
	}
	if p := u.Port(); p != "" {
		if ep.Port, err = strconv.Atoi(p); err != nil {
			return nfService{}, fmt.Errorf("service %s: port %q: %w", s.Name, p, err)
		}
	}
	if ep != (ipEndPoint{}) {
		svc.IPEndPoints = []ipEndPoint{ep}
	}
	return svc, nil
}

type upfInfo struct {
	SNssaiUpfInfoList    []snssaiUpfInfoItem    `json:"sNssaiUpfInfoList"`
	InterfaceUpfInfoList []interfaceUpfInfoItem `json:"interfaceUpfInfoList,omitempty"`
}

type snssaiUpfInfoItem struct {
	SNssai         Snssai           `json:"sNssai"`
	DnnUpfInfoList []dnnUpfInfoItem `json:"dnnUpfInfoList"`
}

type dnnUpfInfoItem struct {
	Dnn string `json:"dnn"`
}

type interfaceUpfInfoItem struct {
	InterfaceType         string   `json:"interfaceType"`
	Ipv4EndpointAddresses []string `json:"ipv4EndpointAddresses"`
}

// Interfaces are the UPF's user-plane addresses for interfaceUpfInfoList; a nil address is left
// out.
type Interfaces struct {
	N3, N6 net.IP
}

func buildProfile(c Config, id, fqdn string, ifs Interfaces, services []Service) (nfProfile, error) {
	p := nfProfile{
		NfInstanceID: id, NfType: "UPF", NfStatus: statusRegistered,
		PlmnList: c.Plmns, Fqdn: fqdn,
	}
	for _, s := range services {
		svc, err := nfServiceOf(s)
		if err != nil {
			return nfProfile{}, err
		}
		if p.NfServiceList == nil {
			p.NfServiceList = map[string]nfService{}
		}
		p.NfServiceList[svc.ServiceInstanceID] = svc
	}
	for _, s := range c.Slices {
		p.SNssais = append(p.SNssais, s.Snssai)
		item := snssaiUpfInfoItem{SNssai: s.Snssai}
		for _, d := range s.Dnns {
			item.DnnUpfInfoList = append(item.DnnUpfInfoList, dnnUpfInfoItem{Dnn: d})
		}
		p.UpfInfo.SNssaiUpfInfoList = append(p.UpfInfo.SNssaiUpfInfoList, item)
	}
	for _, i := range []struct {
		kind string
		ip   net.IP
	}{{"N3", ifs.N3}, {"N6", ifs.N6}} {
		if v4 := i.ip.To4(); v4 != nil {
			p.UpfInfo.InterfaceUpfInfoList = append(p.UpfInfo.InterfaceUpfInfoList,
				interfaceUpfInfoItem{InterfaceType: i.kind, Ipv4EndpointAddresses: []string{v4.String()}})
		}
	}
	return p, nil
}
