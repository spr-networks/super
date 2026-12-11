/*
CoreDHCP runs the low level DHCP protocol

# The API generates and manages IP address space

CoreDHCP's tiny_subnets plugins makes upcalls via a unix socket
into these APIs

wireguardUpdate has also been placed into here since it has to do with device
IP management
*/
package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var gDHCPConfigPath = TEST_PREFIX + "/configs/base/dhcp.json"
var gLANIPPath = TEST_PREFIX + "/configs/base/lanip"
var gDhcpConfig = DHCPConfig{}

type DHCPConfig struct {
	//subnet pool
	TinyNets  []string
	LeaseTime string

	//do we want to maintain client mappings here now? -> lookup into devices and back
	//devices has RecentIP.

	// additional dhcp options?
}

type DHCPRequest struct {
	MAC          string
	Identifier   string
	Name         string
	Iface        string
	ParamReqList string //dhcp option 55, comma separated option numbers
	VendorClass  string //dhcp option 60
}

// this supports wireguard
type AbstractDHCPRequest struct {
	Identifier string
}

type DHCPResponse struct {
	Identifier string
	IP         string
	RouterIP   string
	DNSIP      string
	LeaseTime  string
}

type DHCPFail struct {
	MAC        string
	Identifier string
	Name       string
	Iface      string
	Reason     string
}

var DHCPmtx sync.Mutex

func SUBNETP1(subnet string) string {
	_, ipnet, err := net.ParseCIDR(subnet)
	if err != nil {
		log.Println("failed to parse subnet ip", err)
		return os.Getenv("LANIP")
	}

	return TinyIpDelta(ipnet.IP.String(), 1)
}

func getLANIP() string {
	//this function assumes that the dhcp config lock is held

	if len(gDhcpConfig.TinyNets) == 0 {
		//best effort
		return os.Getenv("LANIP")
	}

	//calculate from the first IP in the first subnet
	return SUBNETP1(gDhcpConfig.TinyNets[0])
}

func updateLanIPs(TinyNets []string) {

	lanif := "sprloop"

	cmd := exec.Command("ip", "addr", "flush", "dev", lanif)
	_, err := cmd.Output()
	if err != nil {
		log.Println("failed to flush", lanif)
		//try adding the dummy loop just in case
		_, err = exec.Command("ip", "link", "add", "name", lanif, "type", "dummy").Output()
		if err != nil {
			log.Println("failed to make dummyif", err)
			return
		}
	}

	for _, subnet := range TinyNets {
		parts := strings.Split(subnet, "/")
		if len(parts) != 2 {
			log.Println("invalid subnet", parts)
			continue
		}
		mask := parts[1]
		lanip := SUBNETP1(subnet)
		_, err = exec.Command("ip", "addr", "add", lanip+"/"+mask, "dev", lanif).Output()
		if err != nil {
			log.Println("failed to add subnet to interface", lanip, mask)
		}
	}

	_, err = exec.Command("ip", "link", "set", "dev", lanif, "up").Output()
	if err != nil {
		log.Println("failed to set link up for", lanif)
		return
	}
}

func initDHCP() {
	DHCPmtx.Lock()
	defer DHCPmtx.Unlock()
	loadDHCPConfig()
}

func migrateDHCP() {
	//start the config with some defaults
	lanip := os.Getenv("LANIP")
	if lanip == "" {
		lanip = "192.168.2.1"
	}
	tiny_net := TinyIpDelta(lanip, -1) + "/24"

	gDhcpConfig.TinyNets = []string{tiny_net}
	gDhcpConfig.LeaseTime = "24h0m0s"

	saveDHCPConfig()
}

func loadDHCPConfig() {
	data, err := ioutil.ReadFile(gDHCPConfigPath)
	if err != nil {
		log.Println(err)

		//use LANIP to establish the DHCP configuration
		migrateDHCP()
	} else {
		err = json.Unmarshal(data, &gDhcpConfig)
		if err != nil {
			log.Println(err)
			return
		}
	}
	updateFirewallSubnets(getLANIP(), gDhcpConfig.TinyNets)
	updateLanIPs(gDhcpConfig.TinyNets)
}

func loadWithLockingDHCPConfig() DHCPConfig {
	DHCPmtx.Lock()
	loadDHCPConfig()
	tmp := gDhcpConfig
	DHCPmtx.Unlock()
	return tmp
}

func saveDHCPConfig() {
	if err := saveFileJSON(gDHCPConfigPath, gDhcpConfig); err != nil {
		log.Fatal(err)
	}

	lanIP := getLANIP()

	err := writeFileAtomic(gLANIPPath, []byte(lanIP), 0600)
	if err != nil {
		log.Fatal(err)
	}

	updateFirewallSubnets(lanIP, gDhcpConfig.TinyNets)
	updateLanIPs(gDhcpConfig.TinyNets)
}

func getSetDhcpConfig(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	DHCPmtx.Lock()
	defer DHCPmtx.Unlock()

	if r.Method == http.MethodGet {
		//reload it from disk before returning it
		loadDHCPConfig()

		json.NewEncoder(w).Encode(gDhcpConfig)
		return
	}

	conf := DHCPConfig{}
	err := json.NewDecoder(r.Body).Decode(&conf)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	//validate tinynets
	subnetRegex := regexp.MustCompile(`^((?:\d{1,2}|1\d{2}|2[0-4]\d|25[0-5])\.){3}(?:\d{1,2}|1\d{2}|2[0-4]\d|25[0-5])(?:\/(?:[1-9]|[1-2]\d|3[0-2]))$`)

	if len(conf.TinyNets) != 0 {
		for _, subnet := range conf.TinyNets {
			if !subnetRegex.MatchString(subnet) {
				http.Error(w, "Invalid subnet in TinyNets", 400)
				return
			}
			// Extract prefix length from subnet
			prefixStr := subnet[strings.IndexByte(subnet, '/')+1:]
			prefix, err := strconv.Atoi(prefixStr)
			if err != nil {
				http.Error(w, "Invalid prefix length for TinyNets", 400)
				return
			}

			if prefix < 8 || prefix > 24 {
				http.Error(w, "Invalid prefix length for TinyNets: "+fmt.Sprint(prefix), 400)
				return
			}
		}
	} else {
		http.Error(w, "Need at least one subnet", 400)
		return
	}

	//reuse the existing lease time if not set
	if conf.LeaseTime == "" {
		conf.LeaseTime = gDhcpConfig.LeaseTime
	} else {
		timeRegex := regexp.MustCompile(`^(\d{1,2})h(\d{1,2})m(\d{1,2})s$`)
		if !timeRegex.MatchString(conf.LeaseTime) {
			http.Error(w, "Invalid lease time", 400)
			return
		}
	}

	gDhcpConfig = conf
	saveDHCPConfig()

	json.NewEncoder(w).Encode(conf)
}

func normalizeName(Name string) string {
	re := regexp.MustCompile("[^a-zA-Z0-9]")
	return trimLower(re.ReplaceAllString(Name, "-"))
}

const dhcpMissingHostname = "defaultmissingname"

func localMappingLabel(name string) string {
	label := strings.Trim(normalizeName(name), "-")
	if len(label) > 63 {
		label = strings.TrimRight(label[:63], "-")
	}
	return label
}

func labelOwnedByOtherDevice(devices map[string]DeviceEntry, key string, label string, IP string) bool {
	for otherKey, other := range devices {
		if otherKey == key || localMappingLabel(other.Name) != label {
			continue
		}
		if IP == "" || other.RecentIP == IP {
			return true
		}
	}
	return false
}

func canPublishDHCPHostname(device DeviceEntry) bool {
	if device.Type == DeviceTypeContainer || device.DeviceDisabled {
		return false
	}
	if slices.ContainsFunc(device.Policies, func(policy string) bool {
		return policy == "guestonly" || policy == "quarantine" || policy == "disabled"
	}) {
		return false
	}
	return len(device.Policies) > 0 || len(device.Groups) > 0
}

func ipHeldByOtherDevice(devices map[string]DeviceEntry, key string, IP string) bool {
	for otherKey, other := range devices {
		if otherKey != key && other.RecentIP == IP {
			return true
		}
	}
	return false
}

type deviceLocalMappingUpdate struct {
	Key              string
	PreviousName     string
	Name             string
	PreviousDHCPName string
	DHCPName         string
	PreviousIP       string
	IP               string
}

func applyDeviceLocalMappings(mappings []DNSHostnameMapping, devices map[string]DeviceEntry, pinned map[string]bool, update deviceLocalMappingUpdate) []DNSHostnameMapping {
	ownedByDevice := func(IP string) bool {
		return IP == update.IP || (update.PreviousIP != "" && IP == update.PreviousIP)
	}

	release := func(hostname string) {
		if pinned[hostname] {
			return
		}
		kept := make([]DNSHostnameMapping, 0, len(mappings))
		for _, mapping := range mappings {
			if mapping.Hostname != hostname || !ownedByDevice(mapping.IPAddress) {
				kept = append(kept, mapping)
			}
		}
		mappings = kept
	}

	label := localMappingLabel(update.Name)
	dhcpLabel := localMappingLabel(update.DHCPName)

	if previousLabel := localMappingLabel(update.PreviousName); previousLabel != "" && previousLabel != label {
		release(previousLabel + ".lan")
	}
	if previousDHCPLabel := localMappingLabel(update.PreviousDHCPName); previousDHCPLabel != "" && previousDHCPLabel != dhcpLabel && previousDHCPLabel != label {
		release(previousDHCPLabel + ".lan")
	}

	if update.IP == "" {
		return mappings
	}

	if update.PreviousIP != "" && update.PreviousIP != update.IP && !ipHeldByOtherDevice(devices, update.Key, update.PreviousIP) {
		moved := make([]DNSHostnameMapping, 0, len(mappings))
		seen := map[DNSHostnameMapping]bool{}
		for _, mapping := range mappings {
			if mapping.IPAddress == update.PreviousIP {
				if pinned[mapping.Hostname] {
					continue
				}
				mapping.IPAddress = update.IP
			}
			if !seen[mapping] {
				seen[mapping] = true
				moved = append(moved, mapping)
			}
		}
		mappings = moved
	}

	claim := func(hostname string, takeOver func(current DNSHostnameMapping) bool) {
		if isReservedDNSHostname(hostname) || pinned[hostname] {
			return
		}
		current, exists := findDNSHostnameMapping(mappings, hostname)
		if exists && !ownedByDevice(current.IPAddress) && !takeOver(current) {
			return
		}
		mappings = upsertDNSHostnameMapping(mappings, DNSHostnameMapping{Hostname: hostname, IPAddress: update.IP})
	}

	if label != "" {
		claim(label+".lan", func(current DNSHostnameMapping) bool {
			return !labelOwnedByOtherDevice(devices, update.Key, label, current.IPAddress)
		})
	}

	if dhcpLabel != "" && dhcpLabel != dhcpMissingHostname && dhcpLabel != label &&
		!isDiscoveryDNSHostname(dhcpLabel+".lan") &&
		canPublishDHCPHostname(devices[update.Key]) &&
		!labelOwnedByOtherDevice(devices, update.Key, dhcpLabel, "") {
		claim(dhcpLabel+".lan", func(DNSHostnameMapping) bool { return false })
	}

	return mappings
}

func updateDeviceLocalMappings(devices map[string]DeviceEntry, update deviceLocalMappingUpdate) {
	for _, IP := range []*string{&update.IP, &update.PreviousIP} {
		if ip := net.ParseIP(*IP); ip != nil {
			*IP = ip.String()
		} else {
			*IP = ""
		}
	}
	if update.IP == "" && update.PreviousIP == "" {
		return
	}

	LocalMappingsmtx.Lock()
	defer LocalMappingsmtx.Unlock()

	mappings, err := readDNSHostnameMappingsLocked()
	if err != nil {
		log.Println("failed to read local DNS mappings", err)
		return
	}
	pinned, err := readPinnedDNSHostnamesLocked()
	if err != nil {
		log.Println("failed to read pinned DNS hostnames", err)
		return
	}
	updated := applyDeviceLocalMappings(mappings, devices, pinned, update)
	if slices.Equal(updated, mappings) {
		return
	}
	if err := writeDNSHostnameMappingsLocked(updated); err != nil {
		log.Println("failed to write local DNS mappings", err)
	}
}

func removeDeletedDeviceLocalMappings(devices map[string]DeviceEntry, deleted []DeviceEntry) {
	IPs := map[string]bool{}
	for _, device := range deleted {
		if ip := net.ParseIP(device.RecentIP); ip != nil {
			IPs[ip.String()] = true
		}
	}
	for _, device := range devices {
		if ip := net.ParseIP(device.RecentIP); ip != nil {
			delete(IPs, ip.String())
		}
	}
	if len(IPs) == 0 {
		return
	}

	LocalMappingsmtx.Lock()
	defer LocalMappingsmtx.Unlock()

	mappings, err := readDNSHostnameMappingsLocked()
	if err != nil {
		log.Println("failed to read local DNS mappings", err)
		return
	}
	kept := make([]DNSHostnameMapping, 0, len(mappings))
	for _, mapping := range mappings {
		if !IPs[mapping.IPAddress] {
			kept = append(kept, mapping)
		}
	}
	if len(kept) == len(mappings) {
		return
	}
	if err := writeDNSHostnameMappingsLocked(kept); err != nil {
		log.Println("failed to write local DNS mappings", err)
	}
}

var SetupDHCPIPv4 = map[string]string{}
var SetupDHCPmtx sync.Mutex
var SetupAP = "wlan0"

func getSetupIP(MAC string) (string, string) {
	SetupDHCPmtx.Lock()
	IP, exists := SetupDHCPIPv4[MAC]
	SetupDHCPmtx.Unlock()
	if exists {
		Router := RouterFromTinyIP(IP)
		return IP, Router
	}
	return "", ""
}

func add_setup_peer(MAC string, IP string, Router string) {
	SetupDHCPmtx.Lock()
	SetupDHCPIPv4[MAC] = IP
	SetupDHCPmtx.Unlock()

	//ensure setup ap is a valid interface for input ports.
	addSetupInterface(SetupAP)
	addSetupDHCPInterface(SetupAP)
	//likewise it should not be a lan interface
	deleteLanInterface(SetupAP)

	//add  route to device
	updateAddr(Router, SetupAP)
}

func handleDHCPResult(MAC string, IP string, Router string, Name string, Iface string) {

	//edge case -> setup mode over SetupAP
	if isSetupMode() && Iface == SetupAP {
		// dont save to devices during setup mode
		//but do update the DHCP list via SetupDHCPIPv4
		add_setup_peer(MAC, IP, Router)
		return
	}

	devices := getDevicesJson()
	val, exists := devices[MAC]

	//wireguard integration: smoothly handle a wireguard device
	//  gaining a MAC for the first time
	if !exists {
		_, val, exists = lookupWGDevice(&devices, "", IP)
		if exists && val.MAC == "" && val.WGPubKey != "" {
			//If an entry has no MAC assigned and does have a WG Pub Key
			//assign a MAC and delete wg pubkey indexing. Will be MAC indexed now
			val.MAC = MAC
			delete(devices, val.WGPubKey)
		} else {
			//did not find a suitable entry
			exists = false
		}
	}

	previousIP := ""
	if exists {
		previousIP = val.RecentIP
	}

	if !exists {
		//create a new device entry
		newDevice := DeviceEntry{}
		newDevice.MAC = MAC
		newDevice.RecentIP = IP
		newDevice.Groups = []string{}
		newDevice.DeviceTags = []string{}
		newDevice.DHCPFirstTime = time.Now().Round(0).String()
		newDevice.DHCPLastTime = newDevice.DHCPFirstTime
		newDevice.DHCPLastInterface = Iface

		//guest ssid defaults
		if strings.Contains(Iface, ExtraBSSPrefix) {
			//guestonly policy -> can only exist on the guest AP
			newDevice.Policies = []string{"wan", "dns", "noapi", "guestonly"}
			newDevice.DeviceTags = []string{"guest"}
		}

		devices[newDevice.MAC] = newDevice
		val = newDevice
	} else {
		//update recent IP
		if val.RecentIP != IP {
			val.RecentIP = IP
			devices[MAC] = val
		}
		//udpate last DHCP Time
		val.DHCPLastTime = time.Now().Round(0).String()
		val.DHCPLastInterface = Iface
		devices[MAC] = val
	}

	previousDHCPName := val.DHCPHostname
	val.DHCPHostname = Name
	devices[MAC] = val

	saveDevicesJson(devices)

	if previousIP != "" && previousIP != IP && val.WGPubKey == "" {
		removeUnusedIPAccess(devices, previousIP)
	}

	notifyFirewallDHCP(val, Iface)
	if val.Type == DeviceTypeContainer {
		FWmtx.Lock()
		authorized := isAuthorizedPluginDeviceLink(
			val.MAC,
			Iface,
			RecentDHCPIface,
			PluginDeviceLinks,
		)
		FWmtx.Unlock()
		if authorized {
			go reconcilePluginNetworkCapabilitiesForDevice(val.MAC)
		}
	}

	// update local mappings file for DNS
	updateDeviceLocalMappings(devices, deviceLocalMappingUpdate{
		Key:              MAC,
		PreviousName:     val.Name,
		Name:             val.Name,
		PreviousDHCPName: previousDHCPName,
		DHCPName:         Name,
		PreviousIP:       previousIP,
		IP:               IP,
	})
}

func dhcpRequest(w http.ResponseWriter, r *http.Request) {
	dhcp := DHCPRequest{}
	err := json.NewDecoder(r.Body).Decode(&dhcp)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	SprbusPublish("dhcp:request", dhcp)

	if dhcp.MAC == "" || dhcp.Iface == "" {
		http.Error(w, "need MAC and Iface to dhcp", 400)
		return
	}

	FWmtx.Lock()
	pluginInterface, pluginIdentityMatches := pluginDHCPInterfaceIdentity(dhcp.MAC, dhcp.Iface, PluginDeviceLinks)
	FWmtx.Unlock()
	if pluginInterface && !pluginIdentityMatches {
		http.Error(w, "Refuse DHCP identity mismatch on plugin interface", http.StatusForbidden)
		return
	}

	wanif := getWanif()
	if dhcp.Iface == wanif {
		http.Error(w, "Refuse dhcp from wanif", 400)
		return
	}

	macsecState := meshMACsecSnapshot()
	var apIfaces []string
	if macsecState.Role == "main" {
		Interfacesmtx.Lock()
		apIfaces = meshMACsecAPInterfaces(loadInterfacesConfigLocked())
		Interfacesmtx.Unlock()
	}

	Groupsmtx.Lock()
	defer Groupsmtx.Unlock()

	Devicesmtx.Lock()
	defer Devicesmtx.Unlock()

	DHCPmtx.Lock()
	defer DHCPmtx.Unlock()

	IP := ""
	Router := ""

	devices := getDevicesJson()
	val, exists := devices[dhcp.MAC]

	if err := meshMACsecCheckDHCP(macsecState, dhcp.MAC, val.RecentIP, dhcp.Iface, exists && meshMACsecWifiDevice(val), apIfaces); err != nil {
		SprbusPublish("dhcp:spoof", DHCPFail{
			Iface:      dhcp.Iface,
			MAC:        dhcp.MAC,
			Identifier: dhcp.Identifier,
			Name:       dhcp.Name,
			Reason:     err.Error(),
		})
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}

	if exists {
		if strings.Contains(dhcp.Iface, ExtraBSSPrefix) {
			//ensure the device had the guestonly policy
			//this should only happen if a MAC is already known for a device
			if !slices.Contains(val.Policies, "guestonly") {
				fail := DHCPFail{}
				fail.Iface = dhcp.Iface
				fail.MAC = dhcp.MAC
				fail.Identifier = dhcp.Identifier
				fail.Name = dhcp.Name
				fail.Reason = "Missing GuestOnly Policy, Possible MAC Spoofing"
				SprbusPublish("dhcp:spoof", fail)
				http.Error(w, "Refuse dhcp from wanif", 400)
				return
			}
		}
	}

	if exists && val.RecentIP != "" && isTinyNetIPLocked(val.RecentIP) {
		IP = val.RecentIP
		Router = RouterFromTinyIP(IP)
	} else {
		if isSetupMode() {
			IP, Router = getSetupIP(dhcp.MAC)
		}
		if IP == "" {
			IP, Router = genNewDeviceIP(&devices)
		}
	}

	if IP == "" {
		log.Println("Failed to find IP address for " + dhcp.MAC)
		http.Error(w, "ip link failed", 400)
		return
	}

	LeaseTime := gDhcpConfig.LeaseTime

	handleDHCPResult(dhcp.MAC, IP, Router, dhcp.Name, dhcp.Iface)

	response := DHCPResponse{dhcp.MAC, IP, Router, getLANIP(), LeaseTime}

	SprbusPublish("dhcp:response", response)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// NOTE: this code will fail on actual big endian archs
func TwiddleTinyIP(net_ip net.IP, delta int) net.IP {
	u := binary.BigEndian.Uint32(net_ip.To4()) + uint32(delta)
	return net.IPv4(byte(u>>24), byte(u>>16), byte(u>>8), byte(u))
}

func TinyIpDelta(IP string, delta int) string {
	return TwiddleTinyIP(net.ParseIP(IP), delta).String()
}

func RouterFromTinyIP(IP string) string {
	return TwiddleTinyIP(net.ParseIP(IP), -1).String()
}

func TinyIPFromRouter(IP string) string {
	return TwiddleTinyIP(net.ParseIP(IP), 1).String()
}

func isTinyNetIP(IP string) bool {
	DHCPmtx.Lock()
	defer DHCPmtx.Unlock()
	return isTinyNetIPLocked(IP)
}

func isTinyNetIPLocked(IP string) bool {
	ip := net.ParseIP(IP)
	if ip == nil {
		return false
	}

	for _, subnetString := range gDhcpConfig.TinyNets {
		// check if theres free IPs in the range
		_, subnet, err := net.ParseCIDR(subnetString)
		if err != nil {
			log.Println("Invalid subnet "+subnetString, err)
			continue
		}

		if subnet.Contains(ip) {
			return true
		}
	}

	return false
}

func isTinyNetDeviceIP(IP string) bool {
	DHCPmtx.Lock()
	defer DHCPmtx.Unlock()
	return isTinyNetDeviceIPLocked(IP)
}

func isTinyNetDeviceIPLocked(IP string) bool {
	//check if an IP belongs not just to a subnet,
	//but that it would be a tinynet device IP
	ip := net.ParseIP(IP)
	if ip == nil {
		return false
	}

	for _, subnetString := range gDhcpConfig.TinyNets {
		// check if theres free IPs in the range
		_, subnet, err := net.ParseCIDR(subnetString)
		if err != nil {
			log.Println("Invalid subnet "+subnetString, err)
			continue
		}
		//get normalized start ip
		start_ip, _, _ := net.ParseCIDR(subnetString)

		device_ip := TwiddleTinyIP(start_ip, 2)

		for {
			if ip.String() == device_ip.String() {
				return true
			}

			device_ip = TwiddleTinyIP(device_ip, 4)
			if !subnet.Contains(device_ip) {
				//ran out of IPs in this subnet
				break
			}
		}

	}

	return false
}

func genNewDeviceIP(devices *map[string]DeviceEntry) (string, string) {
	//assumes DHCPmtx is held
	IPMap := map[string]string{}

	for _, device := range *devices {
		if device.RecentIP != "" {
			if device.MAC != "" {
				IPMap[device.RecentIP] = device.MAC
			} else {
				IPMap[device.RecentIP] = device.WGPubKey
			}
		}
	}

	if isSetupMode() {
		SetupDHCPmtx.Lock()
		for mac, IP := range SetupDHCPIPv4 {
			IPMap[IP] = mac
		}
		SetupDHCPmtx.Unlock()
	}

	/*
	   Each tiny subnet is a /30 containing 4 addresses

	   192.168.2.0 -> route
	   192.168.2.1 -> router
	   192.168.2.2 -> device
	   192.168.2.3 -> broadcast

	   192.168.2.4 -> route
	   192.168.2.5 -> router
	   192.168.2.6 -> device
	   192.168.2.7 -> brodcast

	   MISC: /31s were found to not be supported on all devices.

	*/
	for _, subnetString := range gDhcpConfig.TinyNets {
		// check if theres free IPs in the range
		_, subnet, err := net.ParseCIDR(subnetString)
		if err != nil {
			log.Println("Invalid subnet "+subnetString, err)
			continue
		}

		//get normalied start_ip
		start_ip, _, _ := net.ParseCIDR(subnetString)

		device_ip := TwiddleTinyIP(start_ip, 2)

		for {
			//check if this IP is free
			_, exists := IPMap[device_ip.String()]
			if !exists {
				router := TwiddleTinyIP(device_ip, -1)
				return device_ip.String(), router.String()
			}

			device_ip = TwiddleTinyIP(device_ip, 4)
			if !subnet.Contains(device_ip) {
				//ran out of IPs in this subnet
				break
			}
		}
	}

	//no free IPs found

	log.Println("[-] ERROR: No more IPs left to hand out from subnets")
	return "", ""
}

// Wireguard support

// When an abstract device is added:
// request an IP address, returning a Record on success
// This allows decoupling DHCP records from MAC addresses/UDP DHCP packets.
func abstractDhcpRequest(w http.ResponseWriter, r *http.Request) {
	req := AbstractDHCPRequest{}
	err := json.NewDecoder(r.Body).Decode(&req)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	if req.Identifier == "" || (strings.TrimSpace(req.Identifier) != req.Identifier) ||
		strings.Contains(req.Identifier, " ") ||
		strings.Contains(req.Identifier, "\n") {
		http.Error(w, "Invalid Identifier", 400)
		return
	}

	Groupsmtx.Lock()
	defer Groupsmtx.Unlock()

	Devicesmtx.Lock()
	defer Devicesmtx.Unlock()

	DHCPmtx.Lock()
	defer DHCPmtx.Unlock()

	devices := getDevicesJson()

	//look up the wireguard public
	_, val, exists := lookupWGDevice(&devices, req.Identifier, "")

	IP := ""
	Router := ""

	if exists && val.RecentIP != "" {
		IP = val.RecentIP
		Router = RouterFromTinyIP(IP)
	}

	if IP == "" {
		IP, Router = genNewDeviceIP(&devices)
		if IP != "" && !exists {
			devices[req.Identifier] = DeviceEntry{WGPubKey: req.Identifier, RecentIP: IP, Groups: []string{}, DeviceTags: []string{}}
			saveDevicesJson(devices)
		}
	}

	response := DHCPResponse{req.Identifier, IP, Router, getLANIP(), gDhcpConfig.LeaseTime}
	//return DHCPResponse now
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response)
}

// the wireguard plugin will call for device updates

type WireguardUpdate struct {
	IP        string
	PublicKey string
	Iface     string
	Name      string
}

func wireguardUpdate(w http.ResponseWriter, r *http.Request) {
	wg := WireguardUpdate{}
	err := json.NewDecoder(r.Body).Decode(&wg)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	Groupsmtx.Lock()
	defer Groupsmtx.Unlock()

	Devicesmtx.Lock()
	defer Devicesmtx.Unlock()

	SprbusPublish("wg:update", wg)

	devices := getDevicesJson()
	key, val, exists := lookupWGDevice(&devices, wg.PublicKey, wg.IP)
	deleted := []DeviceEntry{}
	previousIP := ""

	if r.Method == http.MethodDelete {
		//delete a device's public key
		if exists {
			if val.MAC == "" {
				//if no MAC is assigned, delete altogether
				delete(devices, key)
				deleted = append(deleted, val)
			} else {
				//otherwise update the WGPubKey to be empty
				val.WGPubKey = ""
				devices[val.MAC] = val
			}
			//falls through to save
		} else {
			http.Error(w, "Not found", 404)
			return
		}
	} else {
		if !exists {
			//create a new device entry
			newDevice := DeviceEntry{}
			newDevice.RecentIP = wg.IP
			newDevice.WGPubKey = wg.PublicKey
			newDevice.Groups = []string{}
			newDevice.DeviceTags = []string{}
			devices[newDevice.WGPubKey] = newDevice
			val = newDevice
		} else {
			previousIP = val.RecentIP
			//update recent IP
			val.RecentIP = wg.IP
			//override WGPubKey
			if val.WGPubKey != wg.PublicKey {
				val.WGPubKey = wg.PublicKey
			}

			if val.MAC != "" {
				//key by MAC address when available
				if key != val.MAC {
					delete(devices, key)
				}
				devices[val.MAC] = val
				//remove WGPubKey
				delete(devices, val.WGPubKey)
			} else {
				//key by WGPubKey
				if key != val.WGPubKey {
					delete(devices, key)
				}
				devices[val.WGPubKey] = val
			}
		}
	}

	saveDevicesJson(devices)
	removeDeletedDeviceLocalMappings(devices, deleted)
	for _, d := range deleted {
		removeUnusedIPAccess(devices, d.RecentIP)
	}
	if previousIP != "" && previousIP != wg.IP && val.MAC == "" {
		removeUnusedIPAccess(devices, previousIP)
	}

	refreshWireguardDevice(val.MAC, wg.IP, wg.PublicKey, wg.Iface, wg.Name, r.Method == http.MethodPut)
}
