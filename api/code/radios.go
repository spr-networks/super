package main

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/gorilla/mux"
	"io"
	"io/ioutil"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type ExtraBSS struct {
	Ssid             string
	Bssid            string
	Wpa              string
	WpaKeyMgmt       string
	DisableIsolation bool
	GuestPassword    string
}

var ExtraBSSPrefix = ".ap"

var WifidControlSocket = TEST_PREFIX + "/state/wifi/wifid-control.sock"

func getHostapdConfigPath(iface string) string {
	if !isValidIface(iface) {
		return ""
	}

	return TEST_PREFIX + "/configs/wifi/hostapd_" + iface + ".conf"
}

/*
Generate a list of link devices in AP mode
*/
func getAP_Ifaces() []string {
	ret := []string{}

	files, err := ioutil.ReadDir(TEST_PREFIX + "/state/wifi")
	if err != nil {
		fmt.Println("failed to list /state/wifi for control files", err)
		return ret
	}
	for _, f := range files {
		if strings.HasPrefix(f.Name(), "control_") {
			pieces := strings.Split(f.Name(), "_")
			ret = append(ret, pieces[1])
		}
	}

	return ret
}

func doReloadPSKFiles() {
	//generate PSK files for hostapd
	devices := getDevicesJson()

	wpa2 := ""
	sae := ""
	client_deauth := map[string]string{}

	//apple downgrade workaround https://feedbackassistant.apple.com/feedback/9991042
	downgradeWorkaround := true

	for keyval, entry := range devices {
		if entry.DeviceDisabled == true || slices.Contains(entry.Policies, "disabled") {
			if entry.MAC != "" {
				client_deauth[entry.MAC] = entry.RecentIP
			}
			continue
		}

		if keyval == "pending" {
			//set wildcard password at front. hostapd uses a FILO for the sae keys
			if entry.PSKEntry.Type == "sae" {
				sae = entry.PSKEntry.Psk + "|mac=ff:ff:ff:ff:ff:ff" + "\n" + sae
				if downgradeWorkaround {
					wpa2 = "00:00:00:00:00:00 " + entry.PSKEntry.Psk + "\n" + wpa2
				}
			} else if entry.PSKEntry.Type == "wpa2" {
				wpa2 = "00:00:00:00:00:00 " + entry.PSKEntry.Psk + "\n" + wpa2
			}
		} else {
			if entry.PSKEntry.Type == "sae" {
				sae += entry.PSKEntry.Psk + "|mac=" + entry.MAC + "\n"
				if downgradeWorkaround {
					wpa2 += entry.MAC + " " + entry.PSKEntry.Psk + "\n"
				}
			} else if entry.PSKEntry.Type == "wpa2" {
				wpa2 += entry.MAC + " " + entry.PSKEntry.Psk + "\n"
			}
		}
	}

	err := writeFileAtomic(TEST_PREFIX+"/configs/wifi/sae_passwords", []byte(sae), 0600)
	if err != nil {
		log.Fatal(err)
	}
	err = writeFileAtomic(TEST_PREFIX+"/configs/wifi/wpa2pskfile", []byte(wpa2), 0600)
	if err != nil {
		log.Fatal(err)
	}

	for _, iface := range getAP_Ifaces() {
		//reload the hostapd passwords
		if err := reloadHostapdPSK(iface); err != nil {
			fmt.Println(err)
		}
	}

	for mac, ip := range client_deauth {
		deauthStationAtIP(mac, ip)
	}

	//if we are re-loading PSK files, update the mesh plugin to run a device sync
	updateMeshPluginPSKReload(devices)
}

func hostapdSyncMesh(w http.ResponseWriter, r *http.Request) {
	devices := getDevicesJson()
	updateMeshPluginPSKReload(devices)
}

type HostapdConfigEntry struct {
	AutoSelectChannel            bool
	Country_code                 string
	Vht_capab                    string
	Ht_capab                     string
	Hw_mode                      string
	Ieee80211ax                  int
	He_su_beamformer             int
	He_su_beamformee             int
	He_mu_beamformer             int
	Ieee80211be                  int
	Eht_oper_chwidth             int
	Eht_oper_centr_freq_seg0_idx int
	Mld_ap                       int
	Mld                          bool            `json:"mld"`
	LinkID                       int             `json:"link_id"`
	MldLinks                     []MldLinkConfig `json:"mld_links"`
	Ssid                         string
	Channel                      int
	Vht_oper_centr_freq_seg0_idx int
	He_oper_centr_freq_seg0_idx  int
	Vht_oper_chwidth             int
	He_oper_chwidth              int
	Bss_transition               int
	Time_advertisement           int
	Rrm_neighbor_report          int
	Rrm_beacon_report            int
	Rrm_link_measurement_report  int
	Rnr                          int
	Op_class                     int
	Rsn_pairwise                 string
	Rssi_reject_assoc_rssi       int
	Rssi_reject_assoc_timeout    int
	Rssi_ignore_probe_request    int
	Pmf_required                 bool

	//update below Validate when adding strings
}

func (h *HostapdConfigEntry) Validate() error {
	if h.Rnr != 0 && h.Rnr != 1 {
		return fmt.Errorf("Rnr must be 0 or 1")
	}

	// Check for newlines in string fields
	if strings.ContainsAny(h.Country_code, "\n") {
		return fmt.Errorf("Country_code contains newlines")
	}
	if strings.ContainsAny(h.Vht_capab, "\n") {
		return fmt.Errorf("Vht_capab contains newlines")
	}
	if strings.ContainsAny(h.Ht_capab, "\n") {
		return fmt.Errorf("Ht_capab contains newlines")
	}
	if strings.ContainsAny(h.Hw_mode, "\n") {
		return fmt.Errorf("Hw_mode contains newlines")
	}
	if strings.ContainsAny(h.Ssid, "\n") {
		return fmt.Errorf("Ssid contains newlines")
	}

	if strings.ContainsAny(h.Rsn_pairwise, "\n") {
		return fmt.Errorf("Rsn_pairwise contains newlines")
	}

	if len(h.Ssid) > 32 {
		return fmt.Errorf("Ssid exceeds the maximum length of 32")
	}

	//	validSSID := regexp.MustCompile(`^[^!#;+\]\/"\t][^+\]\/"\t]{0,30}[^ +\]\/"\t]$|^[^ !#;+\]\/"\t]$[ \t]+$`).MatchString

	return nil
}

type MldLinkConfig struct {
	LinkID  int     `json:"link_id"`
	MAC     string  `json:"mac,omitempty"`
	Band    float64 `json:"band"`
	Channel int     `json:"channel"`
	Width   int     `json:"width"`
}

func validateMldLinks(associationLinkID int, links []MldLinkConfig) error {
	if associationLinkID < 0 || associationLinkID > 15 {
		return fmt.Errorf("association link_id must be between 0 and 15")
	}
	if len(links) < 2 {
		return fmt.Errorf("mld_links must contain at least two links")
	}
	seen := map[int]bool{}
	for _, link := range links {
		if link.LinkID < 0 || link.LinkID > 15 || seen[link.LinkID] {
			return fmt.Errorf("mld link_id must be unique and between 0 and 15")
		}
		seen[link.LinkID] = true
		if err := validateRustapRadio(link.Channel, link.Width, link.Band, fmt.Sprintf("MLD link %d", link.LinkID)); err != nil {
			return err
		}
		if link.MAC != "" && !validRustapHardwareMAC(link.MAC) {
			return fmt.Errorf("MLD link %d has invalid MAC address", link.LinkID)
		}
	}
	if !seen[associationLinkID] {
		return fmt.Errorf("mld_links must include association link_id %d", associationLinkID)
	}
	return nil
}

func hostapdLinkSockets(iface string) []string {
	entries, err := os.ReadDir(TEST_PREFIX + "/state/wifi/control_" + iface)
	if err != nil {
		return nil
	}
	links := []string{}
	for _, entry := range entries {
		suffix, ok := strings.CutPrefix(entry.Name(), iface+"_link")
		if ok && suffix != "" && strings.Trim(suffix, "0123456789") == "" {
			links = append(links, entry.Name())
		}
	}
	return links
}

func reloadHostapdPSK(iface string) error {
	links := hostapdLinkSockets(iface)
	if len(links) == 0 {
		_, err := RunHostapdCommand(iface, "reload_wpa_psk")
		return err
	}
	var lastErr error
	for _, link := range links {
		if _, err := RunHostapdCommandArray(iface, []string{"-i", link, "reload_wpa_psk"}); err != nil {
			lastErr = err
		}
	}
	return lastErr
}

func parseHostapdStations(out string, m map[string]map[string]string) {
	mac := ""
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "=") {
			pair := strings.Split(line, "=")
			if mac != "" {
				m[mac][pair[0]] = pair[1]
			}
		} else if strings.Contains(line, ":") {
			mac = line
			m[mac] = map[string]string{}
		}
	}
}

func RunHostapdAllStations(iface string) (map[string]map[string]string, error) {
	m := map[string]map[string]string{}
	links := hostapdLinkSockets(iface)
	if len(links) == 0 {
		out, err := RunHostapdCommand(iface, "all_sta")
		if err != nil {
			return nil, err
		}
		parseHostapdStations(out, m)
		return m, nil
	}

	var lastErr error
	queried := false
	for _, link := range links {
		out, err := RunHostapdCommandArray(iface, []string{"-i", link, "all_sta"})
		if err != nil {
			lastErr = err
			continue
		}
		queried = true
		parseHostapdStations(out, m)
	}
	if !queried {
		return nil, lastErr
	}
	return m, nil
}

func RunHostapdStatus(iface string) (map[string]string, error) {
	m := map[string]string{}

	out, err := RunHostapdCommand(iface, "status")
	if err != nil {
		return nil, err
	}

	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "=") {
			pair := strings.Split(line, "=")
			m[pair[0]] = pair[1]
		}

	}
	return m, nil
}

type ChannelParameters struct {
	Mode       string
	Channel    int
	Bandwidth  int
	HT_Enable  bool
	VHT_Enable bool
	HE_Enable  bool
	EHT_Enable bool
}

type CalculatedChannelParameters struct {
	Vht_oper_centr_freq_seg0_idx int
	He_oper_centr_freq_seg0_idx  int
	Eht_oper_centr_freq_seg0_idx int
	Vht_oper_chwidth             int
	He_oper_chwidth              int
	Eht_oper_chwidth             int
	Op_class                     int
	Is_6e                        bool
	Freq1                        int
	Freq2                        int
	Freq3                        int
}

func ChanCalc(mode string, channel int, bw int, ht_enabled bool, vht_enabled bool, he_enabled bool, eht_enabled ...bool) CalculatedChannelParameters {
	freq1 := 0
	freq2 := 0
	freq3 := 0 //for 80+80, not supported right now

	is_6e := false
	eht := len(eht_enabled) > 0 && eht_enabled[0]

	calculated := CalculatedChannelParameters{-1, -1, -1, 0, 0, 0, 0, false, 0, 0, 0}

	//in the future consider always providing Op_class
	//https://android.googlesource.com/platform/external/wpa_supplicant_8/+/master/src/common/ieee802_11_common.c#1889

	base := 5000
	if mode == "b" || mode == "g" {
		//2.4ghz
		base = 2407
		freq1 = 2407 + channel*5
		if channel == 14 {
			//channel 14 goes higher
			freq1 += 7
		}
	} else if mode == "a" {
		//5 ghz
		freq1 = base + channel*5

		if channel%2 == 1 {

			if channel != 149 && channel != 165 {
				//this needs to be  fixed later with https://github.com/spr-networks/super/issues/381
				//	case 128: /* center freqs 42, 58, 106, 122, 138, 155, 171; 80 MHz */
				is_6e = true
			}
			freq1 = 5950 + channel*5
		} else if channel == 2 {
			is_6e = true
			//they assigned numbers with madness.
			freq1 = 5935
		}
	}

	calculated.Is_6e = is_6e

	center_channel := 0

	switch bw {
	case 20:
		//freq1 was all needed
		if is_6e {
			calculated.Op_class = 131
			if channel == 2 {
				calculated.Op_class = 136
			}
		}
	case 40:
		//center is 10 mhz above freq1 center
		center_channel = channel + 2
		if (mode == "b" || mode == "g") && channel >= 8 {
			center_channel = channel - 2
		}
		if is_6e {
			calculated.Op_class = 132
		}
	case 80:
		//center is 30 mhz above freq1 center
		center_channel = channel + 6
		if vht_enabled {
			calculated.Vht_oper_chwidth = 1
		}
		if he_enabled {
			calculated.He_oper_chwidth = 1
		}
		if eht {
			calculated.Eht_oper_chwidth = 1
		}

		if is_6e {
			calculated.Op_class = 133
		} else {
			calculated.Op_class = 128
		}
	case 160:
		center_channel = channel + 14
		if vht_enabled {
			calculated.Vht_oper_chwidth = 2
		}
		if he_enabled {
			calculated.He_oper_chwidth = 2
		}
		if eht {
			calculated.Eht_oper_chwidth = 2
		}
		if is_6e {
			calculated.Op_class = 134
		} else {
			calculated.Op_class = 129
		}
	case 320:
		if is_6e {
			center_channel = ((channel-1)/32)*32 + 31
			calculated.Op_class = 137
			if eht {
				calculated.Eht_oper_chwidth = 9
			}
		}
	case 8080:
		if is_6e {
			calculated.Op_class = 137
		}
	}

	if center_channel != 0 {
		freq2 = base + center_channel*5
		if mode == "a" {
			if vht_enabled {
				calculated.Vht_oper_centr_freq_seg0_idx = center_channel
			}
			if he_enabled {
				calculated.He_oper_centr_freq_seg0_idx = center_channel
			}
			if eht {
				calculated.Eht_oper_centr_freq_seg0_idx = center_channel
			}
		}
	}

	calculated.Freq1 = freq1
	calculated.Freq2 = freq2
	calculated.Freq3 = freq3

	//chan_switch 1 5180 sec_channel_offset=1 center_freq1=5210 bandwidth=80 vht
	return calculated
}

func ChanSwitch(iface string, bw int, freq1 int, freq2 int, ht_enabled bool, vht_enabled bool, he_enabled bool) error {
	cmd := ""
	if bw == 20 {
		cmd = fmt.Sprintf("chan_switch 1 %d bandwidth=20", freq1)
	} else if bw == 40 || bw == 80 || bw == 160 {
		cmd = fmt.Sprintf("chan_switch 1 %d sec_channel_offset=1 center_freq1=%d bandwidth=%d", freq1, freq2, bw)
	} else if bw == 8080 {
		//80 + 80 unsupported for now
		// center_freq1, center_freq2
		return fmt.Errorf("80+80 not supported")
	}

	if ht_enabled {
		cmd += " ht"
	}

	if vht_enabled {
		cmd += " vht"
	}

	if he_enabled {
		cmd += " he"
	}

	fmt.Println("chan_switch command:", cmd)

	result, err := RunHostapdCommandArray(iface, strings.Split(cmd, " "))

	if !strings.Contains(result, "OK") && err == nil {
		err = fmt.Errorf("Failed to run chan_switch %s", result)
	}

	return err
}

func hostapdChannelSwitch(w http.ResponseWriter, r *http.Request) {
	iface := mux.Vars(r)["interface"]
	if !isValidIface(iface) {
		http.Error(w, "Invalid interface", 400)
		return
	}

	channelParams := ChannelParameters{}
	err := json.NewDecoder(r.Body).Decode(&channelParams)

	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	calculated := ChanCalc(channelParams.Mode, channelParams.Channel, channelParams.Bandwidth, channelParams.HT_Enable, channelParams.VHT_Enable, channelParams.HE_Enable, channelParams.EHT_Enable)
	if rustapChannelSwitchIfOwned(w, iface, channelParams, calculated) {
		return
	}
	err = ChanSwitch(iface, channelParams.Bandwidth, calculated.Freq1, calculated.Freq2, channelParams.HT_Enable, channelParams.VHT_Enable, channelParams.HE_Enable)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(calculated)

}

func hostapdChannelCalc(w http.ResponseWriter, r *http.Request) {
	channelParams := ChannelParameters{}
	err := json.NewDecoder(r.Body).Decode(&channelParams)

	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	calculated := ChanCalc(channelParams.Mode, channelParams.Channel, channelParams.Bandwidth, channelParams.HT_Enable, channelParams.VHT_Enable, channelParams.HE_Enable, channelParams.EHT_Enable)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(calculated)

}

func RunHostapdCommandArray(iface string, cmd []string) (string, error) {

	args := append([]string{"-p", "/state/wifi/control_" + iface, "-s", "/state/wifi"}, cmd...)

	outb, err := exec.Command("hostapd_cli", args...).Output()
	if err != nil {
		return "", fmt.Errorf("Failed to execute command %s", cmd)
	}
	return string(outb), nil
}

func RunHostapdCommand(iface string, cmd string) (string, error) {

	outb, err := exec.Command("hostapd_cli", "-p", "/state/wifi/control_"+iface, "-s", "/state/wifi", cmd).Output()
	if err != nil {
		return "", fmt.Errorf("Failed to execute command %s", cmd)
	}
	return string(outb), nil
}

func hostapdStatus(w http.ResponseWriter, r *http.Request) {
	iface := mux.Vars(r)["interface"]
	if !isValidIface(iface) {
		http.Error(w, "Invalid interface", 400)
		return
	}

	status, err := RunHostapdStatus(iface)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(status)
}

func hostapdDeauth(w http.ResponseWriter, r *http.Request) {
	iface := mux.Vars(r)["interface"]
	if !isValidIface(iface) {
		http.Error(w, "Invalid interface", 400)
		return
	}

	var mac string
	if err := json.NewDecoder(r.Body).Decode(&mac); err != nil {
		http.Error(w, "Invalid MAC", 400)
		return
	}
	if !isValidMAC(mac) {
		http.Error(w, "Invalid MAC", 400)
		return
	}

	RunHostapdCommandArray(iface, []string{"disassociate", mac})
	if _, err := RunHostapdCommandArray(iface, []string{"deauthenticate", mac}); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	w.WriteHeader(http.StatusOK)
}

type bssTransitionAPIRequest struct {
	MAC             string
	TargetInterface string
}

type bssTransitionWifidRequest struct {
	SourceInterface string
	MAC             string
	TargetInterface string
}

func wifidControlHTTPClient() http.Client {
	return http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			Dial: func(_, _ string) (net.Conn, error) {
				return net.DialTimeout("unix", WifidControlSocket, 2*time.Second)
			},
		},
	}
}

// hostapdBSSTransition exposes only the parameters needed for an advisory
// 802.11v transition. wifid validates live state and builds the hostapd command.
func hostapdBSSTransition(w http.ResponseWriter, r *http.Request) {
	source := mux.Vars(r)["interface"]
	if !isValidIface(source) {
		http.Error(w, "Invalid source interface", http.StatusBadRequest)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	request := bssTransitionAPIRequest{}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		http.Error(w, "Invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	if !isValidMAC(request.MAC) || !isValidIface(request.TargetInterface) {
		http.Error(w, "Invalid MAC or target interface", http.StatusBadRequest)
		return
	}
	payload, err := json.Marshal(bssTransitionWifidRequest{
		SourceInterface: source,
		MAC:             request.MAC,
		TargetInterface: request.TargetInterface,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	client := wifidControlHTTPClient()
	defer client.CloseIdleConnections()
	proxyRequest, err := http.NewRequest(http.MethodPut, "http://wifid/bss-transition", bytes.NewReader(payload))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	proxyRequest.Header.Set("Content-Type", "application/json")
	response, err := client.Do(proxyRequest)
	if err != nil {
		http.Error(w, "wifid control unavailable: "+err.Error(), http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	if contentType := response.Header.Get("Content-Type"); contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	w.WriteHeader(response.StatusCode)
	_, _ = io.Copy(w, io.LimitReader(response.Body, 64<<10))
}

func proxyWifidRoaming(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body io.Reader
		if r.Method == http.MethodPut {
			r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
			body = r.Body
		}
		request, err := http.NewRequest(r.Method, "http://wifid"+path, body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if r.Method == http.MethodPut {
			request.Header.Set("Content-Type", "application/json")
		}
		client := wifidControlHTTPClient()
		defer client.CloseIdleConnections()
		response, err := client.Do(request)
		if err != nil {
			http.Error(w, "wifid control unavailable: "+err.Error(), http.StatusBadGateway)
			return
		}
		defer response.Body.Close()
		if contentType := response.Header.Get("Content-Type"); contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		w.WriteHeader(response.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(response.Body, 1<<20))
	}
}

func hostapdAllStations(w http.ResponseWriter, r *http.Request) {
	iface := mux.Vars(r)["interface"]
	if !isValidIface(iface) {
		http.Error(w, "Invalid interface", 400)
		return
	}

	stations, err := RunHostapdAllStations(iface)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(stations)
}

func getHostapdJson(iface string) (map[string]interface{}, error) {
	if rustap, ok, err := rustapConfigForInterface(iface); err != nil {
		return nil, err
	} else if ok {
		return rustap, nil
	}
	return readHostapdConfigFile(getHostapdConfigPath(iface))
}

func readHostapdConfigFile(path string) (map[string]interface{}, error) {
	data, err := ioutil.ReadFile(path)
	if err != nil {
		return nil, err
	}

	return parseHostapdConfig(string(data)), nil
}

func parseHostapdConfig(data string) map[string]interface{} {
	conf := map[string]interface{}{}

	for _, line := range strings.Split(data, "\n") {
		if strings.Contains(line, "#spr-gen-bss") {
			//ignore rest of config
			break
		}

		if strings.HasPrefix(line, "#") || !strings.Contains(line, "=") {
			continue
		}

		pieces := strings.SplitN(line, "=", 2)
		key := pieces[0]
		value, err := strconv.ParseUint(pieces[1], 10, 64)
		if err != nil {
			conf[key] = pieces[1]
		} else {
			conf[key] = value
		}
	}

	return conf
}

func hostapdFailsafeStatus(w http.ResponseWriter, r *http.Request) {
	iface := mux.Vars(r)["interface"]
	if !isValidIface(iface) {
		http.Error(w, "Invalid interface", 400)
		return
	}

	Interfacesmtx.Lock()
	defer Interfacesmtx.Unlock()

	//read the old configuration
	config := loadInterfacesConfigLocked()

	status := "ok"

	for _, entry := range config {
		if entry.Name == iface && entry.Enabled == true && entry.Type == "AP" {
			failsafe_path := TEST_PREFIX + "/state/wifi/failsafe_" + iface
			_, err := os.Stat(failsafe_path)
			if err == nil {
				status = "failsafe running"
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(status)
}

func hostapdConfig(w http.ResponseWriter, r *http.Request) {
	iface := mux.Vars(r)["interface"]
	if !isValidIface(iface) {
		http.Error(w, "Invalid interface", 400)
		return
	}

	conf, err := getHostapdJson(iface)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	if conf["backend"] != "rustap" {
		mld, linkID, links, mldErr := readHostapdMldLinks(conf, iface)
		if mldErr != nil {
			http.Error(w, mldErr.Error(), http.StatusBadRequest)
			return
		}
		conf["mld"] = mld
		if mld {
			conf["link_id"] = linkID
			conf["mld_links"] = links
		}
		conf["pmf_required"] = interfacePMFRequired(iface)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(conf)
}

func updateExtraBSSLocked(iface, data, MACOverride string) string {
	return renderExtraBSS(iface, data, MACOverride, loadInterfacesConfigLocked())
}

func renderExtraBSS(iface, data, MACOverride string, config []InterfaceConfig) string {
	// skip previous generation
	idx := strings.Index(data, "#spr-gen-bss")
	if idx != -1 {
		data = data[:idx]
	}
	guestPMF := hostapdPMFLevel(false, hostapdRustapBand(parseHostapdConfig(data), 0) == 6)
	// the mac80211_mt76 manual claims 0x00 for the first AP
	//however on the mt7915e cards it was observed that 0x00 blocks
	// multi bss from working and we should start with 0x02.

	mt76_macs := []int64{0x02, 0x06, 0x0a, 0x0e, 0x12, 0x16, 0x1a, 0x1e}
	extra_index := 0

	had_parent_set := false

	for _, entry := range config {
		if entry.Name == iface && entry.Type == "AP" {

			// populate extra bss info
			for i := 0; i < len(entry.ExtraBSS); i++ {

				if extra_index+1 > len(mt76_macs) {
					continue
				}

				bssid := entry.ExtraBSS[i].Bssid

				if MACOverride != "" {
					bssid = MACOverride
				}

				//main bssid should have LLA to 0, others to 1? bit unclear
				// hostapd said it depends on the driver.
				hexStr := strconv.FormatInt(mt76_macs[extra_index], 16)
				main_bssid := fmt.Sprintf("%02s", hexStr) + bssid[2:]

				hexStr = strconv.FormatInt(mt76_macs[extra_index+1], 16)
				new_bssid := fmt.Sprintf("%02s", hexStr) + bssid[2:]

				extra_index += 1

				if !had_parent_set {
					data += "#spr-gen-bss\n"
					data += "bssid=" + main_bssid + "\n"
					had_parent_set = true
				}

				data += "bss=" + iface + ExtraBSSPrefix + strconv.Itoa(i) + "\n"
				data += "ctrl_interface=/state/wifi/control_" + iface + ".ap" + strconv.Itoa(i) + "\n"
				data += "bssid=" + new_bssid + "\n"
				data += "ssid=" + entry.ExtraBSS[i].Ssid + "\n"
				data += "rrm_neighbor_report=1\n"
				data += "rnr=1\n"
				if entry.ExtraBSS[i].Wpa == "0" {
					// Open AP
				} else {
					data += "wpa=" + entry.ExtraBSS[i].Wpa + "\n"
					data += "wpa_key_mgmt=" + entry.ExtraBSS[i].WpaKeyMgmt + "\n"
					data += "rsn_pairwise=CCMP CCMP-256\n"

					//use a static password
					if entry.ExtraBSS[i].GuestPassword != "" {
						data += "wpa_psk_file=/dev/null\n"
						data += "wpa_passphrase=" + entry.ExtraBSS[i].GuestPassword + "\n"
						if strings.Contains(entry.ExtraBSS[i].WpaKeyMgmt, "SAE") {
							data += "beacon_prot=1\n"
							data += "sae_pwe=2\n"
							data += "sae_psk_file=/dev/null\n"
							data += "sae_password=" + entry.ExtraBSS[i].GuestPassword + "\n"
						}
					} else {
						//or stick to the device password database
						data += "wpa_psk_file=/configs/wifi/wpa2pskfile\n"
						if strings.Contains(entry.ExtraBSS[i].WpaKeyMgmt, "SAE") {
							data += "sae_psk_file=/configs/wifi/sae_passwords\n"
						}
					}
					data += "ieee80211w=" + strconv.Itoa(guestPMF) + "\n"
					if strings.Contains(entry.ExtraBSS[i].WpaKeyMgmt, "SAE") {
						data += "sae_require_mfp=1\n"
					}
				}

				// default enabled
				if !entry.ExtraBSS[i].DisableIsolation {
					data += "ap_isolate=1\n"
					data += "per_sta_vif=1\n"
				}

			}
		}
	}

	return data
}

func updateExtraBSS(iface, data, MACOverride string) string {
	Interfacesmtx.Lock()
	defer Interfacesmtx.Unlock()

	return updateExtraBSSLocked(iface, data, MACOverride)
}

func transition6e(conf map[string]interface{}) {
	//we require PMF
	conf["ieee80211w"] = 2
	conf["country3"] = 0x49
	conf["wpa_key_mgmt"] = "SAE"
}

func relax6e(conf map[string]interface{}) {
	// Preserve an explicitly configured AKM list on ordinary radio updates.
	// In particular, do not weaken SAE-only or re-enable SAE on WPA2-only APs.
	if hostapdStr(conf, "wpa_key_mgmt") == "" {
		conf["wpa_key_mgmt"] = "WPA-PSK WPA-PSK-SHA256 SAE"
	}
}

func hostapdPMFLevel(required, is6GHz bool) int {
	if required || is6GHz {
		return 2
	}
	return 1
}

func applyHostapdPMF(conf map[string]interface{}, required bool) {
	conf["ieee80211w"] = hostapdPMFLevel(required, hostapdRustapBand(conf, 0) == 6)
	if strings.Contains(hostapdStr(conf, "wpa_key_mgmt"), "SAE") {
		conf["sae_require_mfp"] = 1
	}
}

func interfacePMFRequired(iface string) bool {
	Interfacesmtx.Lock()
	defer Interfacesmtx.Unlock()
	return interfacePMFRequiredLocked(iface)
}

func interfacePMFRequiredLocked(iface string) bool {
	for _, entry := range loadInterfacesConfigLocked() {
		if entry.Name == iface {
			return entry.PMFRequired
		}
	}
	return false
}

func setInterfacePMFRequiredLocked(iface string, required bool) error {
	config := loadInterfacesConfigLocked()
	for i := range config {
		if config[i].Name == iface {
			if config[i].PMFRequired == required {
				return nil
			}
			config[i].PMFRequired = required
			return writeInterfacesConfigLocked(config)
		}
	}
	if required {
		return fmt.Errorf("interface %s is not configured", iface)
	}
	return nil
}

func getHostapdMloConfigPath(iface string) string {
	if !isValidIface(iface) {
		return ""
	}
	return TEST_PREFIX + "/configs/wifi/hostapd_" + iface + "_mlo.conf"
}

func hostapdModeForBand(band float64) string {
	if band == 2.4 {
		return "g"
	}
	return "a"
}

func mldLinkByID(links []MldLinkConfig, linkID int) (MldLinkConfig, bool) {
	for _, link := range links {
		if link.LinkID == linkID {
			return link, true
		}
	}
	return MldLinkConfig{}, false
}

func readHostapdMldLinks(primaryConf map[string]interface{}, iface string) (bool, int, []MldLinkConfig, error) {
	mldAP, ok := hostapdUint(primaryConf, "mld_ap")
	if !ok || mldAP != 1 {
		return false, 0, nil, nil
	}
	secondaryConf, err := readHostapdConfigFile(getHostapdMloConfigPath(iface))
	if err != nil {
		return false, 0, nil, fmt.Errorf("read hostapd MLD link config: %w", err)
	}
	primaryChannel, ok := hostapdUint(primaryConf, "channel")
	if !ok {
		return false, 0, nil, fmt.Errorf("hostapd MLD primary link has no channel")
	}
	secondaryChannel, ok := hostapdUint(secondaryConf, "channel")
	if !ok {
		return false, 0, nil, fmt.Errorf("hostapd MLD secondary link has no channel")
	}
	primaryPhy := hostapdRustapPhy(primaryConf)
	secondaryPhy := hostapdRustapPhy(secondaryConf)
	links := []MldLinkConfig{
		{
			LinkID:  0,
			Band:    hostapdRustapBand(primaryConf, int(primaryChannel)),
			Channel: int(primaryChannel),
			Width:   hostapdRustapWidth(primaryConf, primaryPhy),
		},
		{
			LinkID:  1,
			Band:    hostapdRustapBand(secondaryConf, int(secondaryChannel)),
			Channel: int(secondaryChannel),
			Width:   hostapdRustapWidth(secondaryConf, secondaryPhy),
		},
	}
	if err := validateMldLinks(0, links); err != nil {
		return false, 0, nil, fmt.Errorf("invalid hostapd MLD config: %w", err)
	}
	return true, 0, links, nil
}

func generateHostapdMldLinkConfig(primaryConf map[string]interface{}, iface string, link MldLinkConfig, existingLinkConf map[string]interface{}, pmfRequired bool) string {
	hwMode := hostapdModeForBand(link.Band)
	is24GHz := link.Band == 2.4
	is6GHz := link.Band == 6
	calculated := calculateHostapdRadio(link.Band, link.Channel, link.Width, !is6GHz, !is6GHz && !is24GHz, !is24GHz, !is24GHz)

	// Build MLO link config from primary, keeping shared settings
	mloConf := map[string]interface{}{}

	// Copy shared settings from primary
	sharedKeys := []string{
		"interface", "driver", "ssid", "utf8_ssid", "country_code",
		"ieee80211d", "ieee80211h",
		"auth_algs", "wpa", "wpa_key_mgmt", "rsn_pairwise",
		"ieee80211w", "beacon_prot", "sae_require_mfp", "sae_pwe",
		"sae_psk_file", "wpa_psk_file", "sae_track_password",
		"wmm_enabled", "wpa_disable_eapol_key_retries",
		"ap_isolate", "multicast_to_unicast", "tdls_prohibit", "per_sta_vif",
		"ctrl_interface",
		"rnr", "rrm_neighbor_report", "rrm_beacon_report", "rrm_link_measurement_report",
	}

	for _, key := range sharedKeys {
		if val, ok := primaryConf[key]; ok {
			mloConf[key] = val
		}
	}

	// Set MLO link specific parameters
	mloConf["hw_mode"] = hwMode
	mloConf["channel"] = link.Channel
	mloConf["ieee80211be"] = 1
	mloConf["mld_ap"] = 1

	if calculated.Op_class > 0 {
		mloConf["op_class"] = calculated.Op_class
	}

	if calculated.Eht_oper_centr_freq_seg0_idx > 0 {
		mloConf["eht_oper_centr_freq_seg0_idx"] = calculated.Eht_oper_centr_freq_seg0_idx
	}

	if calculated.Eht_oper_chwidth > 0 {
		mloConf["eht_oper_chwidth"] = calculated.Eht_oper_chwidth
	}

	if is24GHz {
		// 2.4 GHz link
		mloConf["ieee80211n"] = 1
		mloConf["ieee80211ax"] = 1
		if val, ok := existingLinkConf["ht_capab"]; ok {
			mloConf["ht_capab"] = val
		}
	} else if is6GHz {
		// 6 GHz specific settings
		mloConf["ieee80211ax"] = 1
		mloConf["he_6ghz_reg_pwr_type"] = 0
		mloConf["unsol_bcast_probe_resp_interval"] = 20
		mloConf["wpa_key_mgmt"] = "SAE"
		mloConf["ieee80211w"] = 2
		if calculated.He_oper_centr_freq_seg0_idx > 0 {
			mloConf["he_oper_centr_freq_seg0_idx"] = calculated.He_oper_centr_freq_seg0_idx
		}
	} else {
		// 5 GHz link
		mloConf["ieee80211n"] = 1
		mloConf["ieee80211ac"] = 1
		mloConf["ieee80211ax"] = 1
		if calculated.Vht_oper_centr_freq_seg0_idx > 0 {
			mloConf["vht_oper_centr_freq_seg0_idx"] = calculated.Vht_oper_centr_freq_seg0_idx
		}
		if calculated.Vht_oper_chwidth > 0 {
			mloConf["vht_oper_chwidth"] = calculated.Vht_oper_chwidth
		}
		if calculated.He_oper_centr_freq_seg0_idx > 0 {
			mloConf["he_oper_centr_freq_seg0_idx"] = calculated.He_oper_centr_freq_seg0_idx
		}
		if calculated.He_oper_chwidth > 0 {
			mloConf["he_oper_chwidth"] = calculated.He_oper_chwidth
		}
		if val, ok := existingLinkConf["ht_capab"]; ok {
			mloConf["ht_capab"] = val
		}
		if val, ok := existingLinkConf["vht_capab"]; ok {
			mloConf["vht_capab"] = val
		}
	}
	applyHostapdPMF(mloConf, pmfRequired)

	data := ""
	for key, value := range mloConf {
		data += fmt.Sprint(key, "=", value, "\n")
	}
	return data
}

func setHostapdCalculatedValue(conf map[string]interface{}, key string, value int) {
	if value > 0 {
		conf[key] = value
	} else {
		delete(conf, key)
	}
}

func applyHostapdRadioSettings(conf map[string]interface{}, channel, width int, band float64, phy string) {
	hwMode := hostapdModeForBand(band)
	phy = strings.ToLower(phy)
	isHE := phy == "ax" || phy == "he" || phy == "be" || phy == "eht"
	isEHT := phy == "be" || phy == "eht"
	isVHT := band == 5 && (phy == "ac" || phy == "vht" || isHE)

	conf["channel"] = channel
	conf["hw_mode"] = hwMode
	conf["ieee80211n"] = 1
	if isVHT {
		conf["ieee80211ac"] = 1
	} else {
		delete(conf, "ieee80211ac")
	}
	if isHE {
		conf["ieee80211ax"] = 1
	} else {
		delete(conf, "ieee80211ax")
	}
	if isEHT {
		conf["ieee80211be"] = 1
	} else {
		delete(conf, "ieee80211be")
	}

	calculated := calculateHostapdRadio(band, channel, width, true, isVHT, isHE, isEHT)
	setHostapdCalculatedValue(conf, "vht_oper_centr_freq_seg0_idx", calculated.Vht_oper_centr_freq_seg0_idx)
	setHostapdCalculatedValue(conf, "he_oper_centr_freq_seg0_idx", calculated.He_oper_centr_freq_seg0_idx)
	setHostapdCalculatedValue(conf, "eht_oper_centr_freq_seg0_idx", calculated.Eht_oper_centr_freq_seg0_idx)
	setHostapdCalculatedValue(conf, "vht_oper_chwidth", calculated.Vht_oper_chwidth)
	setHostapdCalculatedValue(conf, "he_oper_chwidth", calculated.He_oper_chwidth)
	setHostapdCalculatedValue(conf, "eht_oper_chwidth", calculated.Eht_oper_chwidth)
	setHostapdCalculatedValue(conf, "op_class", calculated.Op_class)
	if band == 6 {
		conf["he_6ghz_reg_pwr_type"] = 0
		conf["unsol_bcast_probe_resp_interval"] = 20
		transition6e(conf)
	} else {
		delete(conf, "he_6ghz_reg_pwr_type")
		delete(conf, "he_6ghz_reg_power_type")
		delete(conf, "unsol_bcast_probe_resp_interval")
	}
}

func calculateHostapdRadio(band float64, channel, width int, ht, vht, he, eht bool) CalculatedChannelParameters {
	calculated := ChanCalc(hostapdModeForBand(band), channel, width, ht, vht, he, eht)
	if band != 6 {
		return calculated
	}

	calculated.Is_6e = true
	switch width {
	case 20:
		calculated.Op_class = 131
	case 40:
		calculated.Op_class = 132
	case 80:
		calculated.Op_class = 133
	case 160:
		calculated.Op_class = 134
	case 320:
		centerChannel := ((channel - 1) / 32 * 32) + 31
		calculated.Op_class = 137
		calculated.Eht_oper_chwidth = 9
		calculated.Eht_oper_centr_freq_seg0_idx = centerChannel
	}
	return calculated
}

func hostapdUpdateConfig(w http.ResponseWriter, r *http.Request) {
	iface := mux.Vars(r)["interface"]
	if !isValidIface(iface) {
		http.Error(w, "Invalid interface", 400)
		return
	}
	body, err := ioutil.ReadAll(r.Body)
	if err != nil {
		log.Printf("Error reading body: %v", err)
		http.Error(w, "can't read body", http.StatusBadRequest)
		return
	}
	r.Body = ioutil.NopCloser(bytes.NewBuffer(body))

	if rustapUpdateConfigIfOwned(w, r, iface) {
		return
	}

	Interfacesmtx.Lock()
	locked := true
	defer func() {
		if locked {
			Interfacesmtx.Unlock()
		}
	}()

	conf, err := getHostapdJson(iface)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	newConf := HostapdConfigEntry{}
	r.Body = ioutil.NopCloser(bytes.NewBuffer(body))
	err = json.NewDecoder(r.Body).Decode(&newConf)

	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	err = newConf.Validate()
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	newInput := map[string]interface{}{}
	r.Body = ioutil.NopCloser(bytes.NewBuffer(body))
	err = json.NewDecoder(r.Body).Decode(&newInput)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	for _, legacyKey := range []string{
		"Mlo_channel", "Mlo_bandwidth", "Mlo_hw_mode", "Mlo_ht_capab", "Mlo_vht_capab",
		"mlo_channel", "mlo_bandwidth", "mlo_hw_mode", "mlo_ht_capab", "mlo_vht_capab",
	} {
		if _, supplied := newInput[legacyKey]; supplied {
			http.Error(w, legacyKey+" is obsolete; use mld, link_id, and mld_links", http.StatusBadRequest)
			return
		}
	}

	needRestart := true

	if len(newConf.Ssid) > 0 {
		/* mac80211 state sometimes require a restart when changing ssid name --
		attempting to do a set just creates a secondary name */
		conf["ssid"] = newConf.Ssid
	}

	if newConf.Channel > 0 {
		conf["channel"] = newConf.Channel
	}

	if newConf.AutoSelectChannel {
		conf["channel"] = 0
	}

	if _, ok := newInput["Vht_oper_centr_freq_seg0_idx"]; ok {
		if newConf.Vht_oper_centr_freq_seg0_idx == -1 {
			delete(conf, "vht_oper_centr_freq_seg0_idx")
		} else {
			conf["vht_oper_centr_freq_seg0_idx"] = newConf.Vht_oper_centr_freq_seg0_idx
		}
	}

	if _, ok := newInput["He_oper_centr_freq_seg0_idx"]; ok {
		if newConf.He_oper_centr_freq_seg0_idx == -1 {
			delete(conf, "he_oper_centr_freq_seg0_idx")
		} else {
			conf["he_oper_centr_freq_seg0_idx"] = newConf.He_oper_centr_freq_seg0_idx
		}
	}

	if _, ok := newInput["Hw_mode"]; ok {
		conf["hw_mode"] = newConf.Hw_mode
	}

	if _, ok := newInput["Vht_oper_chwidth"]; ok {
		conf["vht_oper_chwidth"] = newConf.Vht_oper_chwidth
	}

	if _, ok := newInput["He_oper_chwidth"]; ok {
		conf["he_oper_chwidth"] = newConf.He_oper_chwidth
	}

	if _, ok := newInput["Country_code"]; ok {
		conf["country_code"] = newConf.Country_code
	}

	if _, ok := newInput["Vht_capab"]; ok {
		conf["vht_capab"] = newConf.Vht_capab
	}

	if _, ok := newInput["Ht_capab"]; ok {
		conf["ht_capab"] = newConf.Ht_capab
	}

	if _, ok := newInput["Ieee80211ax"]; ok {
		conf["ieee80211ax"] = newConf.Ieee80211ax
	}

	if _, ok := newInput["He_su_beamformer"]; ok {
		conf["he_su_beamformer"] = newConf.He_su_beamformer
	}

	if _, ok := newInput["He_su_beamformee"]; ok {
		conf["he_su_beamformee"] = newConf.He_su_beamformee
	}

	if _, ok := newInput["He_mu_beamformer"]; ok {
		conf["he_mu_beamformer"] = newConf.He_mu_beamformer
	}

	if _, ok := newInput["Ieee80211be"]; ok {
		conf["ieee80211be"] = newConf.Ieee80211be
	}

	if _, ok := newInput["Eht_oper_centr_freq_seg0_idx"]; ok {
		if newConf.Eht_oper_centr_freq_seg0_idx == -1 {
			delete(conf, "eht_oper_centr_freq_seg0_idx")
		} else {
			conf["eht_oper_centr_freq_seg0_idx"] = newConf.Eht_oper_centr_freq_seg0_idx
		}
	}

	if _, ok := newInput["Eht_oper_chwidth"]; ok {
		conf["eht_oper_chwidth"] = newConf.Eht_oper_chwidth
	}

	if _, ok := newInput["Mld_ap"]; ok {
		if newConf.Mld_ap == 0 {
			delete(conf, "mld_ap")
		} else {
			conf["mld_ap"] = newConf.Mld_ap
		}
	}
	if _, ok := newInput["mld"]; ok {
		if newConf.Mld {
			conf["mld_ap"] = 1
		} else {
			delete(conf, "mld_ap")
		}
	}

	if _, ok := newInput["Rrm_neighbor_report"]; ok {
		conf["rrm_neighbor_report"] = newConf.Rrm_neighbor_report
	}

	if _, ok := newInput["Rnr"]; ok {
		conf["rnr"] = newConf.Rnr
	}

	if _, ok := newInput["Rrm_beacon_report"]; ok {
		conf["rrm_beacon_report"] = newConf.Rrm_beacon_report
	}

	if _, ok := newInput["Rrm_link_measurement_report"]; ok {
		conf["Rrm_link_measurement_report"] = newConf.Rrm_link_measurement_report
	}

	if _, ok := newInput["Bss_transition"]; ok {
		conf["bss_transition"] = newConf.Bss_transition
	}

	if _, ok := newInput["Time_advertisement"]; ok {
		conf["time_advertisement"] = newConf.Time_advertisement
	}

	if _, ok := newInput["Rsn_pairwise"]; ok {
		conf["rsn_pairwise"] = newConf.Rsn_pairwise
	}

	if _, ok := newInput["Op_class"]; ok {
		conf["op_class"] = newConf.Op_class

		if newConf.Op_class > 130 && newConf.Op_class < 138 {
			transition6e(conf)
		} else {
			relax6e(conf)
		}
	} else {
		//remove op_class otherwise. in the future we may want to calculate this always.
		delete(conf, "op_class")
		relax6e(conf)
	}

	if _, ok := newInput["Rssi_reject_assoc_rssi"]; ok {
		if newConf.Rssi_reject_assoc_rssi == 0 {
			delete(conf, "rssi_reject_assoc_rssi")
		} else {
			conf["rssi_reject_assoc_rssi"] = newConf.Rssi_reject_assoc_rssi
		}
	}

	if _, ok := newInput["Rssi_reject_assoc_timeout"]; ok {
		if newConf.Rssi_reject_assoc_timeout == 0 {
			delete(conf, "rssi_reject_assoc_timeout")
		} else {
			conf["rssi_reject_assoc_timeout"] = newConf.Rssi_reject_assoc_timeout
		}
	}

	if _, ok := newInput["Rssi_ignore_probe_request"]; ok {
		if newConf.Rssi_ignore_probe_request == 0 {
			delete(conf, "rssi_ignore_probe_request")
		} else {
			conf["rssi_ignore_probe_request"] = newConf.Rssi_ignore_probe_request
		}
	}

	mldEnabled := false
	if value, ok := hostapdUint(conf, "mld_ap"); ok {
		mldEnabled = value == 1
	}
	associationLinkID := newConf.LinkID
	mldLinks := newConf.MldLinks
	_, linksSupplied := newInput["mld_links"]
	if linksSupplied && !mldEnabled {
		http.Error(w, "mld_links requires mld to be enabled", http.StatusBadRequest)
		return
	}
	if mldEnabled {
		if !linksSupplied {
			var readErr error
			_, associationLinkID, mldLinks, readErr = readHostapdMldLinks(conf, iface)
			if readErr != nil {
				http.Error(w, readErr.Error(), http.StatusBadRequest)
				return
			}
		}
		if err := validateMldLinks(associationLinkID, mldLinks); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if len(mldLinks) != 2 {
			http.Error(w, "hostapd fallback currently requires exactly two mld_links", http.StatusBadRequest)
			return
		}
		associationLink, _ := mldLinkByID(mldLinks, associationLinkID)
		applyHostapdRadioSettings(conf, associationLink.Channel, associationLink.Width, associationLink.Band, "be")
		conf["mld_ap"] = 1
	}

	pmfRequired := interfacePMFRequiredLocked(iface)
	if _, ok := newInput["Pmf_required"]; ok {
		pmfRequired = newConf.Pmf_required
	}
	applyHostapdPMF(conf, pmfRequired)

	// write new conf
	data := ""
	for key, value := range conf {
		data += fmt.Sprint(key, "=", value, "\n")
	}

	// if extra BSS is configured for the interface, enable it.
	data = updateExtraBSSLocked(iface, data, "")

	caps, err := radioSecurityForInterface(iface)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	data, err = constrainHostapdSecurity(data, caps)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	conf = parseHostapdConfig(data)

	mloPath := getHostapdMloConfigPath(iface)
	var mloData string
	if mldEnabled {
		var secondaryLink MldLinkConfig
		for _, link := range mldLinks {
			if link.LinkID != associationLinkID {
				secondaryLink = link
				break
			}
		}
		existingLinkConf, _ := readHostapdConfigFile(mloPath)
		mloData, err = constrainHostapdSecurity(generateHostapdMldLinkConfig(conf, iface, secondaryLink, existingLinkConf, pmfRequired), caps)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	// Check both links before replacing either saved config.
	if mldEnabled {
		err = writeFilePairAtomic(getHostapdConfigPath(iface), []byte(data), mloPath, []byte(mloData), 0600)
	} else {
		err = writeFileAtomic(getHostapdConfigPath(iface), []byte(data), 0600)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if mldEnabled {
		conf["mld"] = true
		conf["link_id"] = associationLinkID
		conf["mld_links"] = mldLinks
	} else if _, explicitlyDisabled := newInput["mld"]; explicitlyDisabled {
		if err := os.Remove(mloPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		conf["mld"] = false
		delete(conf, "link_id")
		delete(conf, "mld_links")
	}

	if _, ok := newInput["Pmf_required"]; ok {
		if err := setInterfacePMFRequiredLocked(iface, pmfRequired); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
	}
	conf["pmf_required"] = pmfRequired

	Interfacesmtx.Unlock()
	locked = false

	if !needRestart {
		_, err = RunHostapdCommand(iface, "reload")
		if err != nil {
			fmt.Println(err)
			http.Error(w, err.Error(), 400)
			return
		}
	} else {
		callSuperdRestart("", "wifid")
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(conf)
}

func iwCommand(w http.ResponseWriter, r *http.Request) {
	command := mux.Vars(r)["command"]

	/*
	   allowed commands for now:
	   iw/list, iw/dev iw/dev/wlan0-9/scan
	*/
	validCommand := regexp.MustCompile(`^(list|dev|reg)/?([a-z0-9\.]+\/scan)?$`).MatchString
	if !validCommand(command) {
		fmt.Println("invalid iw command")
		http.Error(w, "Invalid command", 400)
		return
	}

	args := strings.Split(command, "/")
	if command == "reg" {
		args = []string{"reg", "get"}
	}
	cmd := exec.Command("iw", args...)
	data, err := cmd.Output()
	if err != nil {
		fmt.Println("iw command error:", err)
		http.Error(w, err.Error(), 400)
		return
	}

	// iw list, dev, reg and scan are returned as json
	var parse func(string) ([]byte, error)
	switch {
	case command == "list":
		parse = parseIwList
	case command == "dev":
		parse = parseIwDev
	case command == "reg":
		parse = parseIwReg
	case strings.HasSuffix(command, "scan"):
		parse = parseIwScan
	}

	if parse != nil {
		out, err := parse(string(data))
		if err != nil {
			fmt.Println("iwCommand parse error:", err)
			http.Error(w, err.Error(), 400)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		w.Write(out)
		return
	}

	w.Header().Set("Content-Type", "text/plain")
	fmt.Fprintf(w, "%s", string(data))
}

func (e *ExtraBSS) Validate() error {
	// Check for newlines in string fields
	if strings.ContainsAny(e.Ssid, "\n") {
		return fmt.Errorf("Ssid contains newlines")
	}
	if strings.ContainsAny(e.Bssid, "\n") {
		return fmt.Errorf("Bssid contains newlines")
	}
	if strings.ContainsAny(e.Wpa, "\n") {
		return fmt.Errorf("Wpa contains newlines")
	}
	if strings.ContainsAny(e.WpaKeyMgmt, "\n") {
		return fmt.Errorf("WpaKeyMgmt contains newlines")
	}
	if strings.ContainsAny(e.GuestPassword, "\n") {
		return fmt.Errorf("GuestPassword contains newlines")
	}

	return nil
}

func UpdateHostapMACs(Iface, MAC string) {
	// MAC Randomization was on, so update the bss config
	// with the new MAC target
	path := getHostapdConfigPath(Iface)
	data, err := ioutil.ReadFile(path)
	if err != nil {
		log.Printf("Error reading hostapd conf: %v", err)
		return
	}

	dataString := updateExtraBSSLocked(Iface, string(data), MAC)
	dataString, err = prepareHostapdSecurity(Iface, dataString)
	if err != nil {
		log.Printf("Error checking hostapd security: %v", err)
		return
	}
	err = writeFileAtomic(path, []byte(dataString), 0600)
	if err != nil {
		log.Printf("Error writing extrabss in new hostapd conf: %v", err)
	}
}

/*
 Simple upgrade path to using templates
*/
//go:embed hostapd_template.conf
var hostap_template string

func createHostAPTemplate() {
	err := writeFileAtomic(getHostapdConfigPath("template"), []byte(hostap_template), 0600)
	if err != nil {
		fmt.Println("Error creating hostap template")
		return
	}
}

// when interfaces.json is updated, the firewall rules need to
// be applied again
func resetRadioFirewall() {
	Interfacesmtx.Lock()
	config := loadInterfacesConfigLocked()
	Interfacesmtx.Unlock()
	applyRadioInterfaces(config)
}

func hostapdEnableInterface(w http.ResponseWriter, r *http.Request) {
	iface := mux.Vars(r)["interface"]
	if !isValidIface(iface) {
		http.Error(w, "Invalid interface", 400)
		return
	}

	rmac, cmac := getRandomizeBSSIDState(iface)
	//make a call to configure the interface,
	// which ensures that a hostapd configuration is created
	err := configureInterface("AP", "", iface, rmac, cmac)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	//toggle will also kick off the restart
	err = toggleInterface(iface, true)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	//reset firewall rules to match the configuration
	resetRadioFirewall()
}

func hostapdEnableExtraBSS(w http.ResponseWriter, r *http.Request) {
	iface := mux.Vars(r)["interface"]
	if !isValidIface(iface) {
		http.Error(w, "Invalid interface", 400)
		return
	}

	if r.Method == http.MethodDelete {

		//first reset extra bss
		Interfacesmtx.Lock()
		config := loadInterfacesConfigLocked()
		foundEntry := false
		for i, _ := range config {
			if config[i].Name == iface {
				foundEntry = true
				//disable
				config[i].ExtraBSS = []ExtraBSS{}
				break
			}
		}

		if !foundEntry {
			err := fmt.Errorf("interface not found")
			log.Printf("Failed to update interface: %v", err)
			http.Error(w, "Failed to update interface", http.StatusBadRequest)
			Interfacesmtx.Unlock()
			return
		}

		writeInterfacesConfigLocked(config)

		//next, update the configuration to remove evertying after spr-gen
		path := getHostapdConfigPath(iface)
		data, err := ioutil.ReadFile(path)
		if err != nil {
			Interfacesmtx.Unlock()
			log.Printf("Error reading hostapd conf: %v", err)
			http.Error(w, "can't read hostapd config", http.StatusBadRequest)
			return
		}
		dataString := string(data)
		idx := strings.Index(dataString, "#spr-gen-bss")
		if idx != -1 {
			dataString = dataString[:idx]

			err = writeFileAtomic(path, []byte(dataString), 0600)
			if err != nil {
				Interfacesmtx.Unlock()
				log.Printf("Error removing extrabss in new hostapd conf: %v", err)
				http.Error(w, "can't write new hostapd config", http.StatusBadRequest)
				return
			}
		}
		Interfacesmtx.Unlock()

		callSuperdRestart("", "wifid")
		return
	}

	body, err := ioutil.ReadAll(r.Body)
	if err != nil {
		log.Printf("Error reading body: %v", err)
		http.Error(w, "can't read body", http.StatusBadRequest)
		return
	}

	extra := ExtraBSS{}
	r.Body = ioutil.NopCloser(bytes.NewBuffer(body))
	err = json.NewDecoder(r.Body).Decode(&extra)

	if err == nil {
		//validate ExtraBSS
		if extra.Wpa != "1" && extra.Wpa != "2" {
			err = fmt.Errorf("Invalid Wpa value")
		} else if extra.Ssid == "" {
			err = fmt.Errorf("ssid needed")
		} else if extra.Bssid == "" {
			err = fmt.Errorf("bssid needed")
		}

		if err == nil {
			err = extra.Validate()
		}
	}

	if extra.WpaKeyMgmt == "" {
		extra.WpaKeyMgmt = "WPA-PSK WPA-PSK-SHA256"
	}

	if err != nil {
		log.Printf("Error decoding ExtraBSS: %v", err)
		http.Error(w, "can't decode ExtraBSS", http.StatusBadRequest)
		return
	}

	caps, err := radioSecurityForInterface(iface)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	extra.WpaKeyMgmt, _, err = filterSecurityTokens(extra.WpaKeyMgmt, func(token string) bool { return isSAEKeyMgmt(token) && !caps.SAE })
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	Interfacesmtx.Lock()
	path := getHostapdConfigPath(iface)
	data, err := ioutil.ReadFile(path)
	if err != nil {
		Interfacesmtx.Unlock()
		log.Printf("Error reading hostapd conf: %v", err)
		http.Error(w, "can't read hostapd config", http.StatusBadRequest)
		return
	}
	config := loadInterfacesConfigLocked()

	foundEntry := false
	for i, _ := range config {
		if config[i].Name == iface {
			foundEntry = true
			// only one extra BSS is supported for now
			config[i].ExtraBSS = []ExtraBSS{extra}
			break
		}
	}

	if !foundEntry {
		err = fmt.Errorf("interface not found")
		log.Printf("Failed to update interface: %v", err)
		http.Error(w, "Failed to update interface", http.StatusBadRequest)
		Interfacesmtx.Unlock()
		return
	}

	// Render the newly requested BSS, not the previously saved interfaces list.
	dataString, err := constrainHostapdSecurity(renderExtraBSS(iface, string(data), "", config), caps)
	if err == nil {
		err = writeFileAtomic(path, []byte(dataString), 0600)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		Interfacesmtx.Unlock()
		return
	}
	writeInterfacesConfigLocked(config)

	Interfacesmtx.Unlock()

	//restart hostap container
	callSuperdRestart("", "wifid")
}

func hostapdDisableInterface(w http.ResponseWriter, r *http.Request) {
	iface := mux.Vars(r)["interface"]
	if !isValidIface(iface) {
		http.Error(w, "Invalid interface", 400)
		return
	}

	//toggle will also kick off the restart
	err := toggleInterface(iface, false)

	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	//apply firewall rules again
	resetRadioFirewall()
}

func getEnabledAPInterfaces(w http.ResponseWriter, r *http.Request) {
	Interfacesmtx.Lock()
	defer Interfacesmtx.Unlock()

	//read the old configuration
	config := loadInterfacesConfigLocked()

	outputString := ""
	for _, entry := range config {
		if entry.Enabled == true && entry.Type == "AP" {
			outputString += entry.Name + " "
		}
	}

	w.Write([]byte(outputString))
}

func getEnabledVirtualBSSInterfaces(w http.ResponseWriter, r *http.Request) {
	Interfacesmtx.Lock()
	defer Interfacesmtx.Unlock()

	//read the old configuration
	config := loadInterfacesConfigLocked()

	outputString := ""
	for _, entry := range config {
		if entry.Enabled == true && entry.Type == "AP" {

			//only 1 is supported for now.
			if len(entry.ExtraBSS) > 0 {
				//Itoa(i) when more
				outputString += entry.Name + ".ap" + strconv.Itoa(0) + " "
			}
		}
	}

	w.Write([]byte(outputString))
}

func hostapdResetInterface(w http.ResponseWriter, r *http.Request) {
	iface := mux.Vars(r)["interface"]
	if !isValidIface(iface) {
		http.Error(w, "Invalid interface", 400)
		return
	}

	rmac, cmac := getRandomizeBSSIDState(iface)

	Interfacesmtx.Lock()
	//remove the interface configuration and write a fresh one
	path := getHostapdConfigPath(iface)
	_, err := os.Stat(path)
	if err == nil {
		err = os.Rename(path, path+".bak")
		if err != nil {
			Interfacesmtx.Unlock()
			http.Error(w, "Failed to rename hostapd.conf", 400)
			return
		}
	}

	//with the file renamed, configureInterface will write a default config
	if err := configureInterfaceLocked("AP", "", iface, rmac, cmac); err != nil {
		// Preserve the old configuration if capability discovery/reset fails.
		if restoreErr := os.Rename(path+".bak", path); restoreErr != nil && !os.IsNotExist(restoreErr) {
			log.Printf("Failed to restore hostapd config: %v", restoreErr)
		}
		Interfacesmtx.Unlock()
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	Interfacesmtx.Unlock()

	//toggle will also kick off the restart
	err = toggleInterface(iface, true)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

}

func isWifiDevice(entry DeviceEntry) bool {
	//if a PSK is set, it is a wifi station
	return entry.PSKEntry.Type != ""
}

func restartWifi(w http.ResponseWriter, r *http.Request) {
	resetRadioFirewall()
	callSuperdRestart("", "wifid")
}

func restartSetupWifi(w http.ResponseWriter, r *http.Request) {
	resetRadioFirewall()
	callSuperdRestart("wifid-setup/docker-compose.yml", "wifid-setup")
}

func initRadios() {
	copyInterfacesConfigToPublic()
}
