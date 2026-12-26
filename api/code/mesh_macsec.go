package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

type MeshMACsecLink struct {
	LeafIP    string
	Interface string
	Parent    string
	LeafMAC   string
	Mode      string `json:",omitempty"`
	Secured   bool
	Pending   bool `json:",omitempty"`
}

type MeshMACsecState struct {
	Role   string
	Strict bool
	Links  []MeshMACsecLink
}

const meshLinkBridge = "mshbr0"

var MeshMACsecmtx sync.RWMutex
var gMeshMACsec MeshMACsecState
var MeshMACsecStateFile = TEST_PREFIX + "/state/api/mesh_macsec.json"

var meshMACsecIsSecY = isMeshBackhaulInterface
var meshMACsecFetch = fetchMeshMACsecStatus
var meshMACsecPluginEnabled = func() bool { return PluginEnabled("MESH") }
var meshMACsecApplySets = applyMeshMACsecInterfaceSets

func normalizeMeshMAC(mac string) (string, bool) {
	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) != 6 {
		return "", false
	}
	return hw.String(), true
}

func sanitizeMeshMACsecState(raw MeshMACsecState) MeshMACsecState {
	if raw.Role != "main" {
		return MeshMACsecState{}
	}
	out := MeshMACsecState{Role: "main", Strict: raw.Strict, Links: []MeshMACsecLink{}}
	seenIface := map[string]bool{}
	for _, link := range raw.Links {
		if link.Pending {
			continue
		}
		clean := MeshMACsecLink{Secured: link.Secured}
		if ip := net.ParseIP(link.LeafIP); ip != nil {
			clean.LeafIP = ip.String()
		}
		if isValidIface(link.Parent) && len(link.Parent) < 16 {
			clean.Parent = link.Parent
		}
		if link.Interface != "" && isValidIface(link.Interface) && len(link.Interface) < 16 &&
			link.Interface != link.Parent && (!seenIface[link.Interface] || link.Interface == meshLinkBridge) && meshMACsecIsSecY(link.Interface) {
			clean.Interface = link.Interface
			seenIface[link.Interface] = true
		}
		if mac, ok := normalizeMeshMAC(link.LeafMAC); ok {
			clean.LeafMAC = mac
		}
		if link.Mode == "wireguard" || link.Mode == "macsec" {
			clean.Mode = link.Mode
		}
		if !clean.Secured || clean.Interface == "" {
			clean.Secured = false
		}
		out.Links = append(out.Links, clean)
	}
	return out
}

func (s MeshMACsecState) linkIfaces() []string {
	ifaces := []string{}
	for _, link := range s.Links {
		if link.Interface != "" {
			ifaces = append(ifaces, link.Interface)
		}
	}
	return ifaces
}

func (s MeshMACsecState) isLinkIface(iface string) bool {
	if iface == "" {
		return false
	}
	for _, link := range s.Links {
		if link.Interface == iface {
			return true
		}
	}
	return false
}

func (s MeshMACsecState) pinnedLink(mac string, ip string) (MeshMACsecLink, bool) {
	if mac, ok := normalizeMeshMAC(mac); ok {
		for _, link := range s.Links {
			if link.LeafMAC == mac {
				return link, true
			}
		}
	}
	if addr := net.ParseIP(ip); addr != nil {
		for _, link := range s.Links {
			if link.LeafIP != "" && link.LeafIP == addr.String() {
				return link, true
			}
		}
	}
	return MeshMACsecLink{}, false
}

func meshLinkLabel(mode string) string {
	if mode == "wireguard" {
		return "Encrypted Link (WireGuard)"
	}
	return "Encrypted Link (MACsec)"
}

func (s MeshMACsecState) linkLabel() string {
	label := ""
	for _, link := range s.Links {
		next := meshLinkLabel(link.Mode)
		if label != "" && label != next {
			return "Encrypted Link"
		}
		label = next
	}
	if label == "" {
		return "Encrypted Link"
	}
	return label
}

func meshMACsecAPInterfaces(interfaces []InterfaceConfig) []string {
	aps := []string{}
	for _, iface := range interfaces {
		if iface.Type == "AP" && iface.Enabled && iface.Name != "" {
			aps = append(aps, iface.Name)
		}
	}
	return aps
}

func meshMACsecWifiDevice(entry DeviceEntry) bool {
	return isWifiDevice(entry) || slices.Contains(entry.Policies, "guestonly")
}

func meshMACsecWifiAllowed(s MeshMACsecState, iface string, apIfaces []string) bool {
	return iface != "" && (s.isLinkIface(iface) || strings.HasPrefix(iface, "wg") || meshIsAPIface(iface, apIfaces))
}

func meshIsAPIface(iface string, apIfaces []string) bool {
	for _, ap := range apIfaces {
		if iface == ap || strings.HasPrefix(iface, ap+".") {
			return true
		}
	}
	return false
}

var errMeshMACsecPinned = errors.New("Mesh node detected on non Encrypted Link")
var errMeshMACsecPlaintext = errors.New("Encrypted Link is enforced, reject plaintext ethernet")

type meshLinkError struct {
	err  error
	text string
}

func (e meshLinkError) Error() string { return e.text }
func (e meshLinkError) Unwrap() error { return e.err }

func meshMACsecCheckDHCP(s MeshMACsecState, mac string, recentIP string, iface string, wifi bool, apIfaces []string) error {
	if s.Role != "main" {
		return nil
	}
	if pinned, ok := s.pinnedLink(mac, recentIP); ok {
		if pinned.Interface == "" || pinned.Interface != iface {
			return meshLinkError{errMeshMACsecPinned, "Mesh node detected on non " + meshLinkLabel(pinned.Mode)}
		}
		return nil
	}
	if s.Strict && wifi && !meshMACsecWifiAllowed(s, iface, apIfaces) {
		return meshLinkError{errMeshMACsecPlaintext, s.linkLabel() + " is enforced, reject plaintext ethernet"}
	}
	return nil
}

func meshMACsecRouteIface(s MeshMACsecState, mac string, ip string, candidate string, wifi bool, apIfaces []string) (string, bool) {
	if s.Role != "main" {
		return candidate, true
	}
	if pinned, ok := s.pinnedLink(mac, ip); ok {
		return pinned.Interface, pinned.Interface != ""
	}
	if s.Strict && wifi && !meshMACsecWifiAllowed(s, candidate, apIfaces) {
		return "", false
	}
	return candidate, true
}

func (s MeshMACsecState) securedLinkKey() string {
	keys := []string{}
	for _, link := range s.Links {
		if link.Secured && link.Interface != "" && link.LeafIP != "" {
			keys = append(keys, link.LeafIP+"="+link.Interface)
		}
	}
	slices.Sort(keys)
	return strings.Join(keys, ",")
}

func noteMeshStationConnect(mac string, iface string, router string, remoteAddr string) {
	mac, ok := normalizeMeshMAC(mac)
	state := meshMACsecSnapshot()
	host, _, _ := net.SplitHostPort(remoteAddr)
	if !ok || isLeafRouter() || (router != "" && state.Role != "main") || host != router {
		return
	}
	link, _ := state.pinnedLink("", router)
	FWmtx.Lock()
	defer FWmtx.Unlock()
	if link.Secured && link.Interface != "" {
		RecentDHCPIface[mac] = link.Interface
	} else if (router == "" && PluginDeviceLinks[mac] == "" && RecentDHCPIface[mac] != iface) || (router != "" && state.isLinkIface(RecentDHCPIface[mac])) {
		delete(RecentDHCPIface, mac)
	}
}

var meshLeafStationsFetch = fetchAllLeafStations
var meshStationsKey, meshStationsTries = "", 0

func refreshMeshLinkStations(state MeshMACsecState) {
	if key := state.securedLinkKey(); key != meshStationsKey {
		meshStationsKey, meshStationsTries = key, 12
	}
	if meshStationsKey == "" || meshStationsTries == 0 {
		return
	}
	meshStationsTries--
	leaves, err := meshLeafStationsFetch()
	if err != nil {
		return
	}
	where, done := map[string]string{}, true
	for ip, leaf := range leaves {
		iface := ""
		if link, _ := state.pinnedLink("", ip); link.Secured {
			iface = link.Interface
		}
		for mac, info := range leaf.Stations {
			if mac = strings.ToLower(mac); strings.Contains(info["flags"], "[AUTHORIZED]") {
				if old, seen := where[mac]; seen && old != iface {
					where[mac] = ""
				} else {
					where[mac] = iface
				}
			}
		}
	}
	for _, link := range state.Links {
		done = done && (!link.Secured || len(leaves[link.LeafIP].Stations) > 0)
	}
	if done {
		meshStationsTries = 0
	}
	Interfacesmtx.Lock()
	apIfaces := meshMACsecAPInterfaces(loadInterfacesConfigLocked())
	Interfacesmtx.Unlock()
	FWmtx.Lock()
	defer FWmtx.Unlock()
	for mac, iface := range where {
		if iface != "" && !meshIsAPIface(RecentDHCPIface[mac], apIfaces) {
			RecentDHCPIface[mac] = iface
		}
	}
}

func meshKeepDownlinkEntry(isMesh bool, strict bool, disabled bool, vmapName string, entryIface string, meshDownlink string) bool {
	return isMesh && !strict && !disabled && vmapName == "ethernet_filter" && entryIface == meshDownlink
}

func remapMeshMACsecIfaces(prev MeshMACsecState, next MeshMACsecState, recent map[string]string) {
	prevLeaf := map[string]string{}
	for _, link := range prev.Links {
		if link.Interface != "" && link.LeafIP != "" {
			prevLeaf[link.Interface] = link.LeafIP
		}
	}
	nextIface := map[string]string{}
	for _, link := range next.Links {
		if link.LeafIP != "" {
			nextIface[link.LeafIP] = link.Interface
		}
	}
	for mac, iface := range recent {
		leaf, ok := prevLeaf[iface]
		if !ok || nextIface[leaf] == iface || (iface == meshLinkBridge && next.isLinkIface(iface)) {
			continue
		}
		if moved := nextIface[leaf]; moved != "" {
			recent[mac] = moved
		} else {
			delete(recent, mac)
		}
	}
}

func meshMACsecSnapshot() MeshMACsecState {
	MeshMACsecmtx.RLock()
	defer MeshMACsecmtx.RUnlock()
	s := gMeshMACsec
	s.Links = append([]MeshMACsecLink{}, gMeshMACsec.Links...)
	return s
}

func fetchMeshMACsecStatus() (MeshMACsecState, error) {
	state := MeshMACsecState{}
	req, err := http.NewRequest(http.MethodGet, "http://localhost/macsec/status", nil)
	if err != nil {
		return state, err
	}
	c := getMeshdClient()
	c.Timeout = 5 * time.Second
	defer c.CloseIdleConnections()
	resp, err := c.Do(req)
	if err != nil {
		return state, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return state, nil
	}
	if resp.StatusCode != http.StatusOK {
		return state, fmt.Errorf("meshd macsec status %d", resp.StatusCode)
	}
	err = json.NewDecoder(resp.Body).Decode(&state)
	return state, err
}

func loadMeshMACsecState() {
	data, err := os.ReadFile(MeshMACsecStateFile)
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	state := MeshMACsecState{}
	if err != nil || json.Unmarshal(data, &state) != nil {
		updateMeshMACsecState(MeshMACsecState{Role: "main", Strict: true, Links: []MeshMACsecLink{}})
		return
	}
	updateMeshMACsecState(sanitizeMeshMACsecState(state))
}

func updateMeshMACsecState(next MeshMACsecState) {
	MeshMACsecmtx.Lock()
	prev := gMeshMACsec
	if reflect.DeepEqual(prev, next) {
		MeshMACsecmtx.Unlock()
		return
	}
	gMeshMACsec = next
	if data, err := json.Marshal(next); err == nil {
		if err := writeFileAtomic(MeshMACsecStateFile, data, 0600); err != nil {
			log.Println("mesh macsec: failed to persist state", err)
		}
	}
	MeshMACsecmtx.Unlock()

	if prev.Strict != next.Strict || len(prev.Links) != len(next.Links) {
		log.Printf("mesh macsec: %d links, strict=%v\n", len(next.Links), next.Strict)
	}
	FWmtx.Lock()
	remapMeshMACsecIfaces(prev, next, RecentDHCPIface)
	FWmtx.Unlock()
	meshMACsecApplySets(prev.linkIfaces(), next.linkIfaces())
}

func applyMeshMACsecInterfaceSets(prev, next []string) {
	configured := getDownlinkInterfaces()
	for _, iface := range next {
		if !slices.Contains(prev, iface) {
			addWiredLanInterface(iface)
			addLanInterface(iface)
		}
	}
	for _, iface := range prev {
		if !slices.Contains(next, iface) && !slices.Contains(configured, iface) {
			DeleteInterfaceFromSet("wired_lan_interfaces", iface)
			deleteLanInterface(iface)
		}
	}
}

func meshMACsecPoller() {
	loadMeshMACsecState()
	for {
		meshMACsecPollOnce()
		time.Sleep(5 * time.Second)
	}
}

func meshMACsecPollOnce() {
	if isLeafRouter() || !meshMACsecPluginEnabled() {
		updateMeshMACsecState(MeshMACsecState{})
	} else if raw, err := meshMACsecFetch(); err == nil {
		updateMeshMACsecState(sanitizeMeshMACsecState(raw))
	}
	refreshMeshLinkStations(meshMACsecSnapshot())
}
