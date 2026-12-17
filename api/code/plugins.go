package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/ioutil"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

import (
	"github.com/gorilla/mux"
	"github.com/gorilla/websocket"
)

var PlusUser = "lts-super-plus"
var PlusGitHost = "git.plus.supernetworks.org"
var PfwGitURL = "github.com/spr-networks/pfw_extension"
var MeshGitURL = "github.com/spr-networks/mesh_extension"
var PlusPfwGitURL = PlusGitHost + "/spr-networks/pfw_extension"
var PlusMeshGitURL = PlusGitHost + "/spr-networks/mesh_extension"
var PlusAuthGitURL = PlusGitHost + "/spr-networks/plus-auth"

var MeshdSocketPath = TEST_PREFIX + "/state/plugins/mesh/socket"
var DbSocketPath = TEST_PREFIX + "/state/plugins/db/socket"
var CustomComposeAllowPath = TEST_PREFIX + "/configs/base/custom_compose_paths.json"
var PfwRulesPath = TEST_PREFIX + "/configs/pfw/rules.json"
var extensionStartMtx sync.Mutex
var pluginNetworkReconcileOnce sync.Once
var pluginDHCPXDPMtx sync.Mutex

const pluginDHCPXDPObject = "/code/filter_dhcp_mismatch.o"
const pluginDHCPXDPKernelProgramName = "xdp_block_dhcp_"

var runPluginDHCPXDPCommand = func(args ...string) ([]byte, error) {
	return exec.Command("xdp-loader", args...).CombinedOutput()
}

var quarantinePluginDHCPInterface = QuarantineContainerDHCPInterface

const pluginNetworkReconcileInterval = time.Minute * 5

const (
	pluginRuntimeDefault = "default"
	pluginRuntimeKVM     = "kvm"

	sandboxedPluginContentSecurityPolicy = "default-src 'self'"
)

type NetworkCapabilities struct {
	Interface       string
	DeviceMAC       string
	TransparentSink bool
	Policies        []string
	Groups          []string
}

func (p NetworkCapabilities) Matches(q NetworkCapabilities) bool {
	return p.Interface == q.Interface &&
		p.DeviceMAC == q.DeviceMAC &&
		p.TransparentSink == q.TransparentSink &&
		slices.Compare(p.Policies, q.Policies) == 0 &&
		slices.Compare(p.Groups, q.Groups) == 0
}

type PluginConfig struct {
	Name                string
	URI                 string
	UnixPath            string
	Enabled             bool
	Plus                bool
	TokenRequired       bool `json:",omitempty"`
	GitURL              string
	ComposeFilePath     string
	HasUI               bool
	SandboxedUI         *bool `json:",omitempty"`
	HasTopology         bool
	Icon                string
	InstallTokenPath    string
	ScopedPaths         []string
	NetworkCapabilities NetworkCapabilities
	Runtime             string
	AvailableRuntimes   []string
}

func (p PluginConfig) IsUISandboxed() bool {
	return p.SandboxedUI == nil || *p.SandboxedUI
}

type PluginInstallInfo struct {
	PluginConfig
	RuntimeReady             bool
	RuntimeUnavailableReason string `json:",omitempty"`
	FallbackRuntime          string `json:",omitempty"`
	FallbackComposeFilePath  string `json:",omitempty"`
}

type pluginRuntimeHostStatus struct {
	Runtime string
	Ready   bool
	Reason  string
}

func (p PluginConfig) MatchesData(q PluginConfig) bool {
	//compare all but Enabled.
	return p.Name == q.Name &&
		p.URI == q.URI &&
		p.UnixPath == q.UnixPath &&
		p.Plus == q.Plus &&
		p.GitURL == q.GitURL &&
		p.ComposeFilePath == q.ComposeFilePath &&
		p.HasUI == q.HasUI &&
		p.IsUISandboxed() == q.IsUISandboxed() &&
		p.HasTopology == q.HasTopology &&
		p.Icon == q.Icon &&
		p.InstallTokenPath == q.InstallTokenPath &&
		slices.Compare(p.ScopedPaths, q.ScopedPaths) == 0 &&
		p.NetworkCapabilities.Matches(q.NetworkCapabilities) &&
		p.Runtime == q.Runtime
}

var gPlusExtensionDefaults = []PluginConfig{
	{
		Name:            "PFW",
		URI:             "pfw",
		UnixPath:        "/state/plugins/pfw/socket",
		Plus:            true,
		GitURL:          PfwGitURL,
		ComposeFilePath: "plugins/plus/pfw_extension/docker-compose.yml",
		HasTopology:     true,
	},
	{
		Name:            "MESH",
		URI:             "mesh",
		UnixPath:        MeshdSocketPath,
		Plus:            true,
		GitURL:          MeshGitURL,
		ComposeFilePath: "plugins/plus/mesh_extension/docker-compose.yml",
	},
}

func normalizePluginRuntime(runtime string) (string, error) {
	runtime = strings.ToLower(strings.TrimSpace(runtime))
	if runtime == "" {
		return pluginRuntimeDefault, nil
	}
	if runtime != pluginRuntimeDefault && runtime != pluginRuntimeKVM {
		return "", fmt.Errorf("unsupported plugin runtime %q", runtime)
	}
	return runtime, nil
}

func pluginRuntimeHostStatusRequest(runtime string) (pluginRuntimeHostStatus, error) {
	status := pluginRuntimeHostStatus{}
	params := url.Values{"runtime": {runtime}}
	data, statusCode, err := superdRequestMethod(http.MethodGet, "plugin_runtime_status", params, nil)
	if err != nil {
		return status, err
	}
	if statusCode != http.StatusOK {
		return status, fmt.Errorf("superd plugin runtime status error %d: %s", statusCode, string(data))
	}
	if err := json.Unmarshal(data, &status); err != nil {
		return status, err
	}
	return status, nil
}

func pluginInstallInfo(plugin PluginConfig) (PluginInstallInfo, error) {
	runtime, err := normalizePluginRuntime(plugin.Runtime)
	if err != nil {
		return PluginInstallInfo{}, err
	}
	status, err := pluginRuntimeHostStatusRequest(runtime)
	if err != nil {
		return PluginInstallInfo{}, err
	}

	info := PluginInstallInfo{
		PluginConfig:             plugin,
		RuntimeReady:             status.Ready,
		RuntimeUnavailableReason: status.Reason,
	}
	if !status.Ready && slices.Contains(plugin.AvailableRuntimes, pluginRuntimeDefault) {
		info.FallbackRuntime = pluginRuntimeDefault
		info.FallbackComposeFilePath = filepath.ToSlash(filepath.Join(
			filepath.Dir(plugin.ComposeFilePath),
			"docker-compose.yml",
		))
	}
	return info, nil
}

func requirePluginRuntimeReady(plugin PluginConfig) error {
	if !pluginUsesKVM(plugin) {
		return nil
	}
	status, err := pluginRuntimeHostStatusRequest(pluginRuntimeKVM)
	if err != nil {
		return err
	}
	if !status.Ready {
		return errors.New(status.Reason)
	}
	return nil
}

func pluginUsesKVM(plugin PluginConfig) bool {
	runtime, err := normalizePluginRuntime(plugin.Runtime)
	if err == nil && runtime == pluginRuntimeKVM {
		return true
	}
	return plugin.Runtime == "" && filepath.Base(plugin.ComposeFilePath) == "docker-compose-kvm.yml"
}

func pluginUsesDeviceNetwork(plugin PluginConfig) bool {
	return pluginUsesKVM(plugin) && plugin.NetworkCapabilities.DeviceMAC != ""
}

func pluginWithRuntimeAvailability(plugin PluginConfig) PluginConfig {
	if len(plugin.AvailableRuntimes) == 0 && pluginUsesKVM(plugin) {
		plugin.AvailableRuntimes = []string{pluginRuntimeDefault, pluginRuntimeKVM}
	}
	return plugin
}

// Interface matches the bridge name in dyndns/docker-compose.yml
var gDyndnsNetworkCapabilities = NetworkCapabilities{
	Interface: "spr-dyndns",
	Policies:  []string{"wan", "dns"},
}

func dyndnsNetworkCapabilitiesMissing(capabilities NetworkCapabilities) bool {
	if capabilities.Interface != gDyndnsNetworkCapabilities.Interface {
		return true
	}
	for _, policy := range gDyndnsNetworkCapabilities.Policies {
		if !slices.Contains(capabilities.Policies, policy) {
			return true
		}
	}
	return false
}

var gPluginTemplates = []PluginConfig{
	{
		Name:     "dns-block-extension",
		URI:      "dns/block",
		UnixPath: "/state/dns/dns_block_plugin",
		Enabled:  true,
	},
	{
		Name:     "dns-log-extension",
		URI:      "dns/log",
		UnixPath: "/state/dns/dns_log_plugin",
		Enabled:  true,
	},
	{
		Name:     "plugin-lookup",
		URI:      "lookup",
		UnixPath: "/state/plugins/plugin-lookup/lookup_plugin",
		Enabled:  true,
	},
	{
		Name:     "wireguard",
		URI:      "wireguard",
		UnixPath: "/state/plugins/wireguard/wireguard_plugin",
		Enabled:  true,
	},
	{
		Name:                "dyndns",
		URI:                 "dyndns",
		UnixPath:            "/state/plugins/dyndns/dyndns_plugin",
		Enabled:             false,
		ComposeFilePath:     "dyndns/docker-compose.yml",
		NetworkCapabilities: gDyndnsNetworkCapabilities,
	},
	{
		Name:     "db",
		URI:      "db",
		UnixPath: "/state/plugins/db/socket",
		Enabled:  true,
	},
	//these have no API for now
	{
		Name:            "PPP",
		Enabled:         false,
		ComposeFilePath: "ppp/docker-compose.yml",
	},
	{
		Name:            "WIFIUPLINK",
		Enabled:         false,
		ComposeFilePath: "wifi_uplink/docker-compose.yml",
	},
}

func updateConfigPluginDefaults(config *APIConfig) bool {
	//helper for updating the config to include defaults in the template
	//assumes config is locked
	update := false

	covered := []string{}
	for _, entry := range config.Plugins {
		covered = append(covered, entry.Name)
	}

	//merge templates into config.Plugins
	for _, template := range gPluginTemplates {
		hasEntry := false
		for _, name := range covered {
			if name == template.Name {
				hasEntry = true
				break
			}
		}
		if !hasEntry {
			config.Plugins = append(config.Plugins, template)
			update = true
		}
	}

	//handle migrations
	for i, entry := range config.Plugins {
		if entry.Name == "dyndns" {
			if entry.ComposeFilePath == "" {
				config.Plugins[i].ComposeFilePath = "dyndns/docker-compose.yml"
				update = true
			}
			//dyndns runs on its own bridge, without a rule it has no internet
			if dyndnsNetworkCapabilitiesMissing(entry.NetworkCapabilities) {
				config.Plugins[i].NetworkCapabilities = gDyndnsNetworkCapabilities
				update = true
			}
		}

		//sync plus plugin metadata saved before newer fields existed
		if entry.Plus {
			for _, def := range gPlusExtensionDefaults {
				if entry.UnixPath == def.UnixPath && entry.HasTopology != def.HasTopology {
					config.Plugins[i].HasTopology = def.HasTopology
					update = true
				}
			}
		}
	}

	return update

}

func PluginProxy(config PluginConfig) (*httputil.ReverseProxy, error) {
	return &httputil.ReverseProxy{
		Director: func(req *http.Request) {
			req.URL.Scheme = "http"
			req.URL.Host = config.Name

			//Empty headers from the request
			//SECURITY benefit: API extensions do not receive credentials
			req.Header = http.Header{}
		},
		ModifyResponse: func(response *http.Response) error {
			if config.HasUI && config.IsUISandboxed() {
				response.Header.Set("Content-Security-Policy", sandboxedPluginContentSecurityPolicy)
			}
			return nil
		},
		Transport: &http.Transport{
			Dial: func(network, addr string) (net.Conn, error) {
				return net.Dial("unix", config.UnixPath)
			},
		},
	}, nil
}

func PluginRequestHandler(proxy *httputil.ReverseProxy) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		rest := mux.Vars(r)["rest"]
		r.URL.Path = "/" + rest
		proxy.ServeHTTP(w, r)
	}
}

// NOTE this should only forward to /static/css|js/x.y and other static files
func PluginRequestHandlerPublic(proxy *httputil.ReverseProxy) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		rest := mux.Vars(r)["rest"]
		r.URL.Path = "/static/" + rest
		proxy.ServeHTTP(w, r)
	}
}

func PluginRequestHandlerCert(proxy *httputil.ReverseProxy) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = "/cert"
		proxy.ServeHTTP(w, r)
	}
}

const PluginsHostSuffix = ".plugins.spr.lan"

func notStaticPrefix(r *http.Request, _ *mux.RouteMatch) bool {
	return !strings.HasPrefix(r.URL.Path, "/static/")
}

func PluginEnabled(name string) bool {
	Configmtx.Lock()
	defer Configmtx.Unlock()
	return pluginEnabledLocked(name)
}

func pluginEnabledLocked(name string) bool {
	for _, entry := range config.Plugins {
		if entry.Name == name && entry.Enabled == true {
			return true
		}
	}
	return false
}

func PlusEnabled() bool {
	Configmtx.Lock()
	defer Configmtx.Unlock()
	return plusEnabledLocked()
}

func plusEnabledLocked() bool {
	return config.PlusToken != ""
}

func plusExtensionGitURLs(def PluginConfig) []string {
	switch def.GitURL {
	case PfwGitURL:
		return []string{PfwGitURL, PlusPfwGitURL}
	case MeshGitURL:
		return []string{MeshGitURL, PlusMeshGitURL}
	}
	return []string{def.GitURL}
}

func plusExtensionDefaultFor(plugin PluginConfig) *PluginConfig {
	for i := range gPlusExtensionDefaults {
		def := &gPlusExtensionDefaults[i]
		if def.UnixPath == plugin.UnixPath || def.ComposeFilePath == plugin.ComposeFilePath {
			return def
		}
	}
	return nil
}

func extensionRequiresToken(plugin PluginConfig) bool {
	if !plugin.Plus {
		return false
	}
	if def := plusExtensionDefaultFor(plugin); def != nil {
		return def.TokenRequired
	}
	return true
}

func extensionTokenSatisfied(plugin PluginConfig) bool {
	return !extensionRequiresToken(plugin) || plusEnabledLocked()
}

func plusGitCreds(gitURL string) (string, string) {
	if strings.HasPrefix(gitURL, PlusGitHost+"/") && config.PlusToken != "" {
		return PlusUser, config.PlusToken
	}
	return "", ""
}

func validatePlus(plugin PluginConfig) bool {
	//validate PLUS, GitURL and ComposeFilePath is whitelisted.

	//let superd handle validating ComposeFilePath for custom plugins.
	if plugin.Plus == true {
		for _, plusPlugin := range gPlusExtensionDefaults {
			if plusPlugin.ComposeFilePath == plugin.ComposeFilePath &&
				slices.Contains(plusExtensionGitURLs(plusPlugin), plugin.GitURL) {
				return true
			}
		}
		return false
	}

	return true
}

func isBuiltInPlusPlugin(plugin PluginConfig) bool {
	if !plugin.Plus {
		return false
	}
	for _, def := range gPlusExtensionDefaults {
		if plugin.Name == def.Name && plugin.URI == def.URI &&
			plugin.UnixPath == def.UnixPath &&
			plugin.ComposeFilePath == def.ComposeFilePath &&
			slices.Contains(plusExtensionGitURLs(def), plugin.GitURL) {
			canonical := plugin
			canonical.GitURL = def.GitURL
			return def.MatchesData(canonical) &&
				plugin.TokenRequired == def.TokenRequired &&
				slices.Equal(plugin.AvailableRuntimes, def.AvailableRuntimes)
		}
	}
	return false
}

var pluginURIRegexp = regexp.MustCompile(`^[A-Za-z0-9\-]+(?:/[A-Za-z0-9\-]+)*$`)

func pluginURIsOverlap(first string, second string) bool {
	return first == second || strings.HasPrefix(first, second+"/") || strings.HasPrefix(second, first+"/")
}

func pluginURIConflicts(uri string, plugins []PluginConfig, skipIndex int) bool {
	if uri == "" {
		return false
	}
	for index, plugin := range plugins {
		if index != skipIndex && plugin.URI != "" && pluginURIsOverlap(uri, plugin.URI) {
			return true
		}
	}
	return false
}

func getPlugins(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	Configmtx.Lock()
	defer Configmtx.Unlock()

	ret := make([]PluginConfig, len(config.Plugins))
	for i, plugin := range config.Plugins {
		ret[i] = pluginWithRuntimeAvailability(plugin)
	}

	for _, defaultPlusPlugin := range gPlusExtensionDefaults {
		if defaultPlusPlugin.TokenRequired && !plusEnabledLocked() {
			continue
		}
		exists := false
		for _, entry := range config.Plugins {
			if entry.Plus == true && entry.UnixPath == defaultPlusPlugin.UnixPath {
				exists = true
				break
			}
		}

		if !exists {
			ret = append(ret, defaultPlusPlugin)
		}
	}

	json.NewEncoder(w).Encode(ret)
}

// this is a nested function since
// we have to update the router when plugins
// are managed.
func updatePlugins(router *mux.Router, router_public *mux.Router) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		name := mux.Vars(r)["name"]
		name = trimLower(name)

		if name == "" {
			http.Error(w, "Invalid device name", 400)
			return
		}

		plugin := PluginConfig{}
		err := json.NewDecoder(r.Body).Decode(&plugin)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}

		Configmtx.Lock()
		defer Configmtx.Unlock()

		if r.Method == http.MethodDelete {
			found := false
			for idx, entry := range config.Plugins {
				if entry.Name == name {
					config.Plugins = append(config.Plugins[:idx], config.Plugins[idx+1:]...)
					found = true

					// plugin was deleted, take its compose project down
					// (containers + networks); fall back to stop for older superd
					if !downExtension(entry.ComposeFilePath) {
						stopExtension(entry.ComposeFilePath)
					}
					// Remove network capabilities firewall rules
					removePluginNetworkCapabilities(entry)
					// also remove if its a custom plugin
					dirName := filepath.Dir(entry.ComposeFilePath)
					isUserPlugin := regexp.MustCompile(`^plugins/user/[A-Za-z0-9\-]+$`).MatchString
					if isUserPlugin(dirName) {
						removeExtension(entry.ComposeFilePath)
					}

					break
				}
			}

			if !found {
				http.Error(w, "Not found", 404)
				return
			}
		} else {
			// validate
			validName := regexp.MustCompile(`^[A-Za-z0-9\-]+$`).MatchString
			validUnixPath := regexp.MustCompile(`^[A-Za-z0-9\/\-\._]+$`).MatchString

			if !validName(plugin.Name) {
				http.Error(w, "Invalid Name", 400)
				return
			}

			if plugin.URI != "" && !pluginURIRegexp.MatchString(plugin.URI) {
				http.Error(w, "Invalid URI", 400)
				return
			}

			if plugin.UnixPath != "" && !validUnixPath(plugin.UnixPath) {
				http.Error(w, "Invalid UnixPath", 400)
				return
			}

			if plugin.Runtime != "" {
				runtime, err := normalizePluginRuntime(plugin.Runtime)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				plugin.Runtime = runtime
			}

			// check if exists -- if so update, else create a new entry
			found := false
			idx := -1
			oldComposeFilePath := plugin.ComposeFilePath
			currentPlugin := PluginConfig{}

			for idx_, entry := range config.Plugins {
				idx = idx_
				if entry.Name == name || entry.Name == plugin.Name {
					found = true
					currentPlugin = entry
					oldComposeFilePath = entry.ComposeFilePath
					break
				}
			}

			skipIndex := -1
			if found {
				skipIndex = idx
			}
			if pluginURIConflicts(plugin.URI, config.Plugins, skipIndex) {
				http.Error(w, "Invalid URI: overlaps another plugin URI", http.StatusBadRequest)
				return
			}

			//make sure these are known plus
			if !validatePlus(plugin) {
				http.Error(w, "invalid plugin options", 400)
				return
			}

			if !isBuiltInPlusPlugin(plugin) &&
				(!found || !currentPlugin.MatchesData(plugin)) &&
				!hasValidJwtOtpHeader("admin", r) {
				http.Redirect(w, r, "/auth/validate", http.StatusFound)
				return
			}

			if !plugin.Plus && plugin.GitURL != "" && !found {
				if !downloadUserExtension(plugin.GitURL, false) {
					fmt.Println("Failed to download extension " + plugin.GitURL)
				}
			}

			if plugin.Plus && plugin.GitURL != "" && !found && extensionTokenSatisfied(plugin) {
				if !downloadPlusExtension(plugin.GitURL) {
					fmt.Println("Failed to download extension " + plugin.GitURL)
					// fall thru, dont fail
				}
			}

			if !found {
				config.Plugins = append(config.Plugins, plugin)
			} else {
				currentRuntime, _ := normalizePluginRuntime(currentPlugin.Runtime)
				desiredRuntime, _ := normalizePluginRuntime(plugin.Runtime)
				runtimeChanged := currentRuntime != desiredRuntime
				networkCapabilitiesChanged := !currentPlugin.NetworkCapabilities.Matches(plugin.NetworkCapabilities)
				networkStateChanged := networkCapabilitiesChanged || runtimeChanged
				if networkStateChanged {
					removePluginNetworkCapabilities(currentPlugin)
				}

				if runtimeChanged {
					plugin.Runtime = desiredRuntime
					if plugin.Enabled {
						if err := preparePluginNetworkCapabilities(plugin); err != nil {
							removePluginNetworkCapabilities(plugin)
							if currentPlugin.Enabled {
								applyPluginNetworkCapabilitiesRetry(currentPlugin)
							}
							http.Error(w, "Failed to authorize plugin network: "+err.Error(), http.StatusInternalServerError)
							return
						}
					}
					selection, err := switchExtensionRuntime(currentPlugin, desiredRuntime, plugin.Enabled)
					if err != nil {
						removePluginNetworkCapabilities(plugin)
						if currentPlugin.Enabled {
							applyPluginNetworkCapabilitiesRetry(currentPlugin)
						}
						http.Error(w, "Failed to switch plugin runtime: "+err.Error(), http.StatusInternalServerError)
						return
					}
					plugin.Runtime = selection.Runtime
					plugin.ComposeFilePath = selection.ComposeFilePath
					plugin.AvailableRuntimes = selection.AvailableRuntimes
				}
				if plugin.Enabled == false {
					if !runtimeChanged {
						stopExtension(oldComposeFilePath)
					}
					// Remove network capabilities firewall rules
					if !networkStateChanged {
						removePluginNetworkCapabilities(currentPlugin)
					}

					//wireguard is built-in (no compose); bring its interface down
					if name == "wireguard" {
						callWireguardDown()
					}
				}
				config.Plugins[idx] = plugin
				if plugin.Enabled && networkStateChanged {
					applyPluginNetworkCapabilitiesRetry(plugin)
				}
			}
		}

		saveConfigLocked()
		PluginRoutes(router, router_public)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(config.Plugins)
	}
}

func PluginRoutes(external_router_authenticated *mux.Router, external_router_public *mux.Router) {
	for _, entry := range config.Plugins {
		if !entry.Enabled {
			continue
		}

		if entry.URI == "" || entry.UnixPath == "" {
			//skip entires with no URI OR no config.UnixPath
			continue
		}

		proxy, err := PluginProxy(entry)
		if err != nil {
			panic(err)
		}

		external_router_authenticated.HandleFunc("/plugins/"+entry.URI+"/", PluginRequestHandler(proxy))
		external_router_authenticated.HandleFunc("/plugins/"+entry.URI+"/"+"{rest:.*}", PluginRequestHandler(proxy))

		// auth-less exception to avoid MITM attacks on Auth Token.
		if entry.Plus && entry.URI == "mesh" {
			external_router_public.HandleFunc("/mesh/cert", PluginRequestHandlerCert(proxy))
		}

		if entry.HasUI {
			//plugin index.html is fetch with auth @ /plugins/xyz/index.html
			//static files are available at /admin/custom_plugin/xyz/static/css|js/ to match the react url

			external_router_public.HandleFunc("/admin/custom_plugin/"+entry.URI+"/static/"+"{rest:.*}", PluginRequestHandlerPublic(proxy))

			//create a ws proxy handler
			// for future consideration
			//external_router_public.HandleFunc("/admin/custom_plugin/ws/"+entry.URI+"/"+"{rest:.*}", WebSocketPluginHandler(entry))

		}

		vhost := entry.URI + PluginsHostSuffix
		external_router_authenticated.Host(vhost).MatcherFunc(notStaticPrefix).Handler(proxy)
		if entry.HasUI {
			external_router_public.Host(vhost).PathPrefix("/static/").Handler(proxy)
		}
	}

	pluginNetworkReconcileOnce.Do(func() {
		go pluginNetworkCapabilitiesReconcileLoop()
	})

	//start extension
	withRetry(30, 3, startExtensionServices)
}

func withRetry(interval int, attempts int, target func() error) {
	go func() {

		for i := 0; i < attempts; i++ {
			err := target()
			if err == nil {
				break
			}

			time.Sleep(time.Duration(interval) * time.Second)
		}
	}()
}

func restartPlugin(name string) {
	Configmtx.Lock()
	defer Configmtx.Unlock()

	for _, entry := range config.Plugins {
		//carefully only send restart if enabled is set
		//in case caller does not check.
		if entry.Name == name && entry.Enabled == true {
			if entry.ComposeFilePath != "" {
				started := runPluginStartWithNetworkPrepared(entry, func() bool {
					callSuperdRestart(entry.ComposeFilePath, "")
					return true
				})
				if started {
					applyPluginNetworkCapabilitiesRetry(entry)
				}
			}
		}
	}

}

func handleRestartPlugin(w http.ResponseWriter, r *http.Request) {
	name := mux.Vars(r)["name"]
	restartPlugin(name)
}

func enablePlugin(name string) bool {
	//returns true if a change was made
	Configmtx.Lock()
	defer Configmtx.Unlock()
	ret := false

	if !pluginEnabledLocked(name) {
		//enable it

		for i, entry := range config.Plugins {
			if entry.Name == name {
				config.Plugins[i].Enabled = true
				if entry.ComposeFilePath != "" {
					ret = runPluginStartWithNetworkPrepared(entry, func() bool {
						return startExtension(entry.ComposeFilePath)
					})
					if ret {
						applyPluginNetworkCapabilitiesRetry(entry)
					}
				}
				break
			}
		}

		saveConfigLocked()
	}

	return ret
}

// PLUS feature support

func validPlusToken(token string) bool {
	validToken := regexp.MustCompile(`^[A-Za-z0-9_]{40}$`).MatchString
	if !validToken(token) {
		fmt.Println("invalid token format")
		return false
	}

	cmd := exec.Command("git", "ls-remote", "https://"+PlusUser+":"+token+"@"+PlusAuthGitURL)
	stdout, err := cmd.Output()

	if err != nil {
		fmt.Println("git ls-remote failed", err)
		fmt.Println(cmd)
		return false
	}

	if strings.Contains(string(stdout), "HEAD") {
		return true
	}

	fmt.Println("ls-remote failed to get expected result")
	return false
}

func plusTokenValid(w http.ResponseWriter, r *http.Request) {
	Configmtx.Lock()
	token := config.PlusToken
	Configmtx.Unlock()

	if token == "" {
		http.Error(w, "Empty plus token", 400)
		return
	}
	valid := validPlusToken(token)
	if valid {
		//200 for valid
		return
	}

	http.Error(w, "Invalid plus token", 400)
}

func plusToken(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		Configmtx.Lock()
		token := config.PlusToken
		Configmtx.Unlock()
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(token)
		return
	}

	//PUT
	token := ""
	err := json.NewDecoder(r.Body).Decode(&token)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	Configmtx.Lock()
	defer Configmtx.Unlock()

	if !validPlusToken(token) {
		http.Error(w, "Invalid token", 400)
		return
	}

	config.PlusToken = token
	saveConfigLocked()
	fmt.Println("[+] Installed token")

	if err := installPlus(); err != nil {
		fmt.Println("[-] Plus install issue:", err)
		http.Error(w, "Token saved, but Plus install had errors: "+err.Error(), 500)
	}
}

func getSuperdClient() http.Client {
	c := http.Client{Timeout: 120 * time.Second}
	c.Transport = &http.Transport{
		Dial: func(network, addr string) (net.Conn, error) {
			return net.Dial("unix", SuperdSocketPath)
		},
	}
	return c
}

func getMeshdClient() http.Client {
	c := http.Client{Timeout: 20 * time.Second}
	c.Transport = &http.Transport{
		Dial: func(network, addr string) (net.Conn, error) {
			return net.Dial("unix", MeshdSocketPath)
		},
	}
	return c
}

type GitOptions struct {
	Username   string
	Secret     string
	Plus       bool
	AutoConfig bool
}

func superdRequest(pathname string, params url.Values, body io.Reader) ([]byte, error) {
	data, statusCode, err := superdRequestMethod(http.MethodPut, pathname, params, body)

	if statusCode != http.StatusOK {
		fmt.Println("superd call failed for ", pathname, "params=", params, ". status=", statusCode)
		return data, errors.New("Got invalid status code from superd")
	}

	return data, err
}

func superdRequestMethod(method string, pathname string, params url.Values, body io.Reader) ([]byte, int, error) {
	u := url.URL{Scheme: "http", Host: "localhost"}
	u.Path = pathname
	u.RawQuery = params.Encode()

	req, err := http.NewRequest(method, u.String(), body)
	if err != nil {
		return nil, -1, err
	}

	c := getSuperdClient()
	defer c.CloseIdleConnections()

	resp, err := c.Do(req)
	if err != nil {
		fmt.Println("superd request failed", err)
		return nil, -1, err
	}

	defer resp.Body.Close()
	data, err := ioutil.ReadAll(resp.Body)
	if err != nil {
		return nil, resp.StatusCode, err
	}

	return data, resp.StatusCode, err
}

func ghcrSuperdLogin() bool {
	if config.PlusToken == "" {
		return false
	}

	creds := GitOptions{PlusUser, config.PlusToken, true, false}
	jsonValue, _ := json.Marshal(creds)

	_, err := superdRequest("ghcr_auth", url.Values{}, bytes.NewBuffer(jsonValue))
	if err != nil {
		return false
	}

	return true
}

func generatePFWAPIToken() {
	//install API token for PLUS
	pfw_token, err := generateOrGetToken("PLUS-API-Token", []string{})

	//now save the rules.json with this token
	pfw_config := make(map[string]interface{})

	data, err := os.ReadFile(PfwRulesPath)
	if err == nil {
		//read existing configuration
		_ = json.Unmarshal(data, &pfw_config)
	}

	//set the API token
	pfw_config["APIToken"] = pfw_token.Token

	file, _ := json.MarshalIndent(pfw_config, "", " ")
	err = writeFileAtomic(PfwRulesPath, file, 0600)
	if err != nil {
		fmt.Println("failed to write pfw configuration", err)
	}

}

func pfwProvisioned() bool {
	data, err := os.ReadFile(PfwRulesPath)
	if err != nil {
		return false
	}
	var rules struct{ APIToken string }
	return json.Unmarshal(data, &rules) == nil && rules.APIToken != ""
}

func downloadExtension(user string, secret string, gitURL string, Plus bool, AutoConfig bool) (bool, bool) {
	params := url.Values{}
	params.Set("git_url", gitURL)

	creds := GitOptions{user, secret, Plus, AutoConfig}
	jsonValue, _ := json.Marshal(creds)

	if AutoConfig {
		//check if the directory already exists and make an event
		_, statusCode, _ := superdRequestMethod(http.MethodGet, "user_plugin_exists", params, nil)
		if statusCode == 200 {
			SprbusPublish("plugin:download:exists", map[string]string{"GitURL": gitURL})
		}
	}

	data, err := superdRequest("update_git", params, bytes.NewBuffer(jsonValue))
	if err != nil {
		SprbusPublish("plugin:download:failure", map[string]string{"GitURL": gitURL, "Reason": err.Error()})
		return false, false
	}

	SprbusPublish("plugin:download:success", map[string]string{"GitURL": gitURL})

	if AutoConfig {
		plugin := PluginConfig{}
		err = json.Unmarshal(data, &plugin)
		if err == nil {
			plugin.GitURL = gitURL
			if err := requirePluginRuntimeReady(plugin); err != nil {
				SprbusPublish("plugin:install:failure", map[string]string{"GitURL": gitURL, "Reason": err.Error()})
				return true, false
			}
			return true, installUserPluginConfig(plugin)
		} else {
			SprbusPublish("plugin:install:failure", map[string]string{"GitURL": gitURL, "Reason": err.Error()})
			return false, false
		}
	}

	var result struct{ Changed bool }
	json.Unmarshal(data, &result)
	return result.Changed, true
}

func downloadPlusExtension(gitURL string) bool {
	user, secret := plusGitCreds(gitURL)
	_, ret := downloadExtension(user, secret, gitURL, true, false)
	if ret == true && (gitURL == PfwGitURL || gitURL == PlusPfwGitURL) {
		generatePFWAPIToken()
	}
	return ret
}

func downloadUserExtension(gitURL string, AutoConfig bool) bool {
	_, ret := downloadExtension("", "", gitURL, false, AutoConfig)
	return ret
}

func startExtension(composeFilePath string) bool {
	if composeFilePath == "" {
		//no-op
		return true
	}

	_, err := superdRequest("start", url.Values{"compose_file": {composeFilePath}}, nil)
	if err != nil {
		return false
	}

	return true
}

type pluginRuntimeSelection struct {
	Runtime           string
	ComposeFilePath   string
	AvailableRuntimes []string
}

func switchExtensionRuntime(current PluginConfig, runtime string, start bool) (pluginRuntimeSelection, error) {
	selection := pluginRuntimeSelection{}
	params := url.Values{
		"compose_file": {current.ComposeFilePath},
		"runtime":      {runtime},
		"start":        {"0"},
		"rollback":     {"0"},
	}
	if start {
		params.Set("start", "1")
	}
	if current.Enabled {
		params.Set("rollback", "1")
	}
	data, err := superdRequest("switch_plugin_runtime", params, nil)
	if err != nil {
		return selection, err
	}
	if err := json.Unmarshal(data, &selection); err != nil {
		return selection, err
	}
	return selection, nil
}

func preparePluginNetworkCapabilities(plugin PluginConfig) error {
	capabilities := plugin.NetworkCapabilities
	if capabilities.Interface == "" ||
		!pluginUsesDeviceNetwork(plugin) {
		return nil
	}
	ensurePluginBridge(plugin)
	return preparePluginDeviceNetworkCapabilities(plugin)
}

var pluginBridgeExists = func(iface string) bool {
	_, err := net.InterfaceByName(iface)
	return err == nil
}

var createPluginNetworks = updateExtension

func ensurePluginBridge(plugin PluginConfig) {
	if plugin.ComposeFilePath == "" ||
		pluginBridgeExists(plugin.NetworkCapabilities.Interface) {
		return
	}
	if !createPluginNetworks(plugin.ComposeFilePath) {
		fmt.Printf("Warning: Failed to create network for plugin %s\n", plugin.Name)
	}
}

func runPluginStartWithNetworkPreparer(
	plugin PluginConfig,
	prepare func(PluginConfig) error,
	start func() bool,
) bool {
	if err := prepare(plugin); err != nil {
		fmt.Printf("Warning: Refusing to start plugin %s before its device network is authorized: %v\n", plugin.Name, err)
		return false
	}
	return start()
}

func runPluginStartWithNetworkPrepared(plugin PluginConfig, start func() bool) bool {
	return runPluginStartWithNetworkPreparer(plugin, preparePluginNetworkCapabilities, start)
}

func applyPluginNetworkCapabilitiesRetry(plugin PluginConfig) {
	go func() {
		var err error
		for i := 0; i < 36; i++ {
			err = applyPluginNetworkCapabilities(plugin)
			if err == nil {
				return
			}
			time.Sleep(5 * time.Second)
		}
		fmt.Printf("Warning: Failed to apply network capabilities for plugin %s: %v\n", plugin.Name, err)
	}()
}

func pluginNetworkCapabilitiesReconcileLoop() {
	reconcilePluginNetworkCapabilities()

	ticker := time.NewTicker(pluginNetworkReconcileInterval)
	defer ticker.Stop()
	for range ticker.C {
		reconcilePluginNetworkCapabilities()
	}
}

func reconcilePluginNetworkCapabilities() {
	Configmtx.Lock()
	plugins := append([]PluginConfig(nil), config.Plugins...)
	Configmtx.Unlock()

	for _, plugin := range plugins {
		if !plugin.Enabled {
			continue
		}
		if err := applyPluginNetworkCapabilities(plugin); err != nil {
			log.Printf("Failed to reconcile network capabilities for plugin %s: %v", plugin.Name, err)
		}
	}
}

func reconcilePluginNetworkCapabilitiesForDevice(mac string) {
	Configmtx.Lock()
	plugins := append([]PluginConfig(nil), config.Plugins...)
	Configmtx.Unlock()

	for _, plugin := range plugins {
		if !plugin.Enabled || !pluginUsesDeviceNetwork(plugin) {
			continue
		}
		pluginMAC, err := pluginDeviceMAC(plugin)
		if err != nil || pluginMAC != mac {
			continue
		}
		if err := applyPluginNetworkCapabilities(plugin); err != nil {
			log.Printf("Failed to reconcile network capabilities for plugin %s: %v", plugin.Name, err)
		}
	}
}

func checkCurrentPluginNetworkRules(rules []CustomInterfaceRule, desired CustomInterfaceRule) (bool, []CustomInterfaceRule) {
	hasCurrent := false
	stale := []CustomInterfaceRule{}
	for _, existing := range rules {
		if existing.RuleName != desired.RuleName {
			continue
		}
		if existing.Equals(&desired) {
			hasCurrent = true
			continue
		}
		stale = append(stale, existing)
	}
	return hasCurrent, stale
}

func removePluginCustomInterfaceRulesLocked(pluginName string) error {
	ruleName := "Plugin-" + pluginName
	rules := []CustomInterfaceRule{}
	for _, rule := range gFirewallConfig.CustomInterfaceRules {
		if rule.RuleName == ruleName {
			rules = append(rules, rule)
		}
	}

	var firstErr error
	for _, rule := range rules {
		if err := modifyCustomInterfaceRulesImpl(rule, true); err != nil {
			fmt.Printf("Failed to remove stale rule %s (%s): %v\n", rule.RuleName, rule.SrcIP, err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

func pluginDeviceMAC(plugin PluginConfig) (string, error) {
	mac := trimLower(plugin.NetworkCapabilities.DeviceMAC)
	if !isValidMAC(mac) {
		return "", fmt.Errorf("invalid device MAC for plugin %s", plugin.Name)
	}

	hw, err := net.ParseMAC(mac)
	if err != nil || len(hw) != 6 || hw[0]&1 != 0 {
		return "", fmt.Errorf("device MAC for plugin %s must be a six-octet unicast address", plugin.Name)
	}
	mac = hw.String()
	if mac == "00:00:00:00:00:00" {
		return "", fmt.Errorf("device MAC for plugin %s must not be the zero address", plugin.Name)
	}

	return mac, nil
}

func newPluginDevice(plugin PluginConfig, mac string) DeviceEntry {
	return DeviceEntry{
		Name:       plugin.Name,
		Type:       DeviceTypeContainer,
		MAC:        mac,
		DeviceTags: []string{},
	}
}

func ensurePluginDHCPXDP(iface string) error {
	pluginDHCPXDPMtx.Lock()
	defer pluginDHCPXDPMtx.Unlock()

	status, statusErr := runPluginDHCPXDPCommand("status", iface)
	if statusErr == nil && bytes.Contains(status, []byte(pluginDHCPXDPKernelProgramName)) {
		return nil
	}

	output, err := runPluginDHCPXDPCommand(
		"load", "-m", "skb", iface, pluginDHCPXDPObject,
	)
	if err != nil {
		return fmt.Errorf("attach DHCP XDP filter to %s: %w: %s", iface, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func securePluginContainerInterface(plugin PluginConfig) error {
	if !isValidIface(plugin.NetworkCapabilities.Interface) ||
		len(plugin.NetworkCapabilities.Interface) >= 16 {
		return fmt.Errorf("invalid container interface for plugin %s", plugin.Name)
	}
	FWmtx.Lock()
	err := quarantinePluginDHCPInterface(plugin.NetworkCapabilities.Interface)
	if err == nil {
		deleteLanInterface(plugin.NetworkCapabilities.Interface)
	}
	FWmtx.Unlock()
	if err != nil {
		return fmt.Errorf("block DHCP before securing plugin %s: %w", plugin.Name, err)
	}
	if err := ensurePluginDHCPXDP(plugin.NetworkCapabilities.Interface); err != nil {
		return fmt.Errorf("secure DHCP for plugin %s: %w", plugin.Name, err)
	}
	return nil
}

func preparePluginDeviceNetworkCapabilities(plugin PluginConfig) error {
	if err := securePluginContainerInterface(plugin); err != nil {
		return err
	}

	mac, err := pluginDeviceMAC(plugin)
	if err != nil {
		return err
	}

	FWmtx.Lock()
	err = GetElementFromMapComplex(
		"inet", "filter", "dhcp_access",
		[]string{plugin.NetworkCapabilities.Interface, mac},
	)
	if err != nil {
		err = AddElementToMapComplex(
			"inet", "filter", "dhcp_access",
			[]string{plugin.NetworkCapabilities.Interface, mac},
			"accept",
		)
	}
	if err == nil {
		PluginDeviceLinks[mac] = plugin.NetworkCapabilities.Interface
	}
	FWmtx.Unlock()
	if err != nil {
		return fmt.Errorf("authorize DHCP for plugin %s: %w", plugin.Name, err)
	}

	Groupsmtx.Lock()
	defer Groupsmtx.Unlock()
	Devicesmtx.Lock()
	defer Devicesmtx.Unlock()

	devices := getDevicesJson()
	if devices == nil {
		devices = map[string]DeviceEntry{}
	}
	dev, exists := devices[mac]
	if !exists {
		dev = newPluginDevice(plugin, mac)
	}
	hadDevicePolicy := len(dev.Policies) != 0 || len(dev.Groups) != 0
	deviceChanged := !exists ||
		hadDevicePolicy
	if dev.Name == "" {
		dev.Name = plugin.Name
		deviceChanged = true
	}
	if dev.MAC != mac {
		dev.MAC = mac
		deviceChanged = true
	}
	if dev.Type != DeviceTypeContainer {
		dev.Type = DeviceTypeContainer
		deviceChanged = true
	}
	dev.Policies = []string{}
	dev.Groups = []string{}
	groupConfig := getGroupsJson()
	if deviceChanged {
		devices[mac] = dev
		saveDevicesJson(devices)

		if exists {
			SprbusPublish("device:update", scrubDevice(dev))
		} else {
			SprbusPublish("device:save", scrubDevice(dev))
		}
	}
	if hadDevicePolicy &&
		dev.RecentIP != "" &&
		dev.DHCPLastInterface == plugin.NetworkCapabilities.Interface {
		refreshDeviceGroupsAndPolicy(devices, groupConfig, dev)
	}

	return nil
}

func pluginDeviceIPFromDevices(plugin PluginConfig, mac string, devices map[string]DeviceEntry) (string, error) {
	dev, exists := devices[mac]
	if !exists || dev.Type != DeviceTypeContainer {
		return "", fmt.Errorf("waiting for DHCP lease for plugin %s", plugin.Name)
	}
	if dev.DHCPLastInterface != plugin.NetworkCapabilities.Interface {
		return "", fmt.Errorf(
			"plugin %s DHCP interface is %q, want %q",
			plugin.Name,
			dev.DHCPLastInterface,
			plugin.NetworkCapabilities.Interface,
		)
	}
	ip := net.ParseIP(dev.RecentIP)
	if ip == nil || ip.To4() == nil {
		return "", fmt.Errorf("plugin %s has no valid IPv4 DHCP lease", plugin.Name)
	}
	return ip.String(), nil
}

func getPluginDeviceIP(plugin PluginConfig) (string, error) {
	mac, err := pluginDeviceMAC(plugin)
	if err != nil {
		return "", err
	}

	Devicesmtx.Lock()
	defer Devicesmtx.Unlock()
	return pluginDeviceIPFromDevices(plugin, mac, getDevicesJson())
}

func ensurePluginDeviceEthernetRule(plugin PluginConfig, sourceIP string) error {
	mac, err := pluginDeviceMAC(plugin)
	if err != nil {
		return err
	}

	FWmtx.Lock()
	defer FWmtx.Unlock()
	if err := ensurePluginEthernetRuleLocked(sourceIP, plugin.NetworkCapabilities.Interface, mac); err != nil {
		return err
	}
	if plugin.NetworkCapabilities.TransparentSink {
		return setPluginTransparentSinkInterfaceLocked(plugin.NetworkCapabilities.Interface, true)
	}
	return nil
}

func setPluginTransparentSinkInterfaceLocked(iface string, enabled bool) error {
	data, err := ListSetJSON("inet", "filter", "transparent_sink_interfaces")
	if err != nil {
		return err
	}
	if strings.Contains(string(data), `"`+iface+`"`) == enabled {
		return nil
	}
	if enabled {
		return AddInterfaceToSetWithTable("inet", "filter", "transparent_sink_interfaces", iface)
	}
	return DeleteInterfaceFromSetWithTable("inet", "filter", "transparent_sink_interfaces", iface)
}

func ensurePluginEthernetRuleLocked(sourceIP string, iface string, mac string) error {
	if GetMACVerdictElement(
		"inet",
		"filter",
		"ethernet_filter",
		sourceIP,
		iface,
		mac,
		"return",
	) == nil {
		return nil
	}
	return AddMACVerdictElement(
		"inet",
		"filter",
		"ethernet_filter",
		sourceIP,
		iface,
		mac,
		"return",
	)
}

func ensurePluginContainerEthernetRules(plugin PluginConfig, identities []pluginContainerIdentity) error {
	FWmtx.Lock()
	defer FWmtx.Unlock()

	if err := addContainerInterface(plugin.NetworkCapabilities.Interface); err != nil {
		return err
	}
	for _, identity := range identities {
		if err := ensurePluginEthernetRuleLocked(
			identity.IP,
			plugin.NetworkCapabilities.Interface,
			identity.MAC,
		); err != nil {
			return err
		}
	}
	return nil
}

func applyPluginCustomInterfaceRule(plugin PluginConfig, sourceIP string) error {
	rule := CustomInterfaceRule{
		BaseRule: BaseRule{
			RuleName: "Plugin-" + plugin.Name,
			Disabled: false,
		},
		Interface: plugin.NetworkCapabilities.Interface,
		SrcIP:     sourceIP,
		RouteDst:  "",
		Policies:  plugin.NetworkCapabilities.Policies,
		Groups:    plugin.NetworkCapabilities.Groups,
		Tags:      []string{},
	}

	ensureCustomInterfaceRuleGroups(rule.Groups)
	FWmtx.Lock()
	hasCurrent, stale := checkCurrentPluginNetworkRules(gFirewallConfig.CustomInterfaceRules, rule)
	var staleErr error
	for _, old := range stale {
		if err := modifyCustomInterfaceRulesImpl(old, true); err != nil {
			fmt.Printf("Failed to remove stale rule %s (%s): %v\n", old.RuleName, old.SrcIP, err)
			if staleErr == nil {
				staleErr = err
			}
		}
	}
	var err error
	if !hasCurrent {
		err = modifyCustomInterfaceRulesImpl(rule, false)
	} else if slices.Contains(rule.Policies, "wan") && GetElementFromMapComplex(
		"inet", "filter", "fwd_iface_wan", []string{rule.Interface, rule.SrcIP},
	) != nil {
		err = AddElementToMapComplex(
			"inet", "filter", "fwd_iface_wan", []string{rule.Interface, rule.SrcIP}, "accept",
		)
	}
	FWmtx.Unlock()

	if err != nil {
		if strings.Contains(err.Error(), "Duplicate rule") {
			return nil
		}
		return err
	}
	if staleErr != nil {
		return staleErr
	}

	if !hasCurrent || len(stale) > 0 {
		fmt.Printf("Applied network capabilities for plugin %s\n", plugin.Name)
	}
	return nil
}

func applyPluginNetworkCapabilities(plugin PluginConfig) error {
	if plugin.NetworkCapabilities.Interface == "" {
		return nil
	}

	if pluginUsesDeviceNetwork(plugin) {
		if err := preparePluginDeviceNetworkCapabilities(plugin); err != nil {
			return err
		}
		sourceIP, err := getPluginDeviceIP(plugin)
		if err != nil {
			return err
		}
		if err := ensurePluginDeviceEthernetRule(plugin, sourceIP); err != nil {
			return err
		}
		if len(plugin.NetworkCapabilities.Policies) == 0 {
			return nil
		}
		return applyPluginCustomInterfaceRule(plugin, sourceIP)
	}

	if err := securePluginContainerInterface(plugin); err != nil {
		return err
	}
	identities, err := getPluginContainerIdentities(plugin.NetworkCapabilities.Interface)
	if err != nil {
		return err
	}
	if err := ensurePluginContainerEthernetRules(plugin, identities); err != nil {
		return err
	}
	if len(plugin.NetworkCapabilities.Policies) == 0 {
		return nil
	}
	return applyPluginCustomInterfaceRule(plugin, identities[0].IP)
}

func removePluginNetworkCapabilities(plugin PluginConfig) error {
	// Only remove if NetworkCapabilities are defined
	if plugin.NetworkCapabilities.Interface == "" {
		return nil
	}

	if pluginUsesDeviceNetwork(plugin) {
		mac, err := pluginDeviceMAC(plugin)
		if err != nil {
			return err
		}
		sourceIP, _ := getPluginDeviceIP(plugin)

		FWmtx.Lock()
		deleteContainerInterface(plugin.NetworkCapabilities.Interface)
		delete(RecentDHCPIface, mac)
		delete(PluginDeviceLinks, mac)
		if GetElementFromMapComplex(
			"inet", "filter", "dhcp_access",
			[]string{plugin.NetworkCapabilities.Interface, mac},
		) == nil {
			err = DeleteElementFromMapComplex(
				"inet", "filter", "dhcp_access",
				[]string{plugin.NetworkCapabilities.Interface, mac},
			)
		}
		if cleanupErr := removePluginCustomInterfaceRulesLocked(plugin.Name); err == nil {
			err = cleanupErr
		}
		if sourceIP != "" && GetMACVerdictElement(
			"inet",
			"filter",
			"ethernet_filter",
			sourceIP,
			plugin.NetworkCapabilities.Interface,
			mac,
			"return",
		) == nil {
			if cleanupErr := DeleteMACVerdictElement(
				"inet",
				"filter",
				"ethernet_filter",
				sourceIP,
				plugin.NetworkCapabilities.Interface,
				mac,
				"return",
			); err == nil {
				err = cleanupErr
			}
		}
		if plugin.NetworkCapabilities.TransparentSink {
			if cleanupErr := setPluginTransparentSinkInterfaceLocked(plugin.NetworkCapabilities.Interface, false); err == nil {
				err = cleanupErr
			}
		}
		FWmtx.Unlock()
		return err
	}

	identities, _ := getPluginContainerIdentities(plugin.NetworkCapabilities.Interface)
	FWmtx.Lock()
	defer FWmtx.Unlock()

	deleteContainerInterface(plugin.NetworkCapabilities.Interface)
	err := removePluginCustomInterfaceRulesLocked(plugin.Name)
	for _, identity := range identities {
		if GetMACVerdictElement(
			"inet",
			"filter",
			"ethernet_filter",
			identity.IP,
			plugin.NetworkCapabilities.Interface,
			identity.MAC,
			"return",
		) == nil {
			cleanupErr := DeleteMACVerdictElement(
				"inet",
				"filter",
				"ethernet_filter",
				identity.IP,
				plugin.NetworkCapabilities.Interface,
				identity.MAC,
				"return",
			)
			if err == nil {
				err = cleanupErr
			}
		}
	}
	if err != nil {
		fmt.Printf("Failed to remove network capabilities for plugin %s: %v\n", plugin.Name, err)
		return err
	}

	fmt.Printf("Removed network capabilities for plugin %s\n", plugin.Name)
	return nil
}

type pluginContainerIdentity struct {
	IP  string
	MAC string
}

func getPluginContainerIdentities(interfaceName string) ([]pluginContainerIdentity, error) {
	// Compose normally prefixes network names with its project name, while
	// NetworkCapabilities.Interface is the Linux bridge name. Try the direct
	// name first for explicitly named networks, then resolve project-scoped
	// networks by their bridge driver option.
	directData, directErr := dockerInfoRequest("networks", interfaceName)
	if directErr == nil {
		if identities, err := pluginContainerIdentitiesFromNetwork(directData); err == nil {
			return identities, nil
		}
	}

	data, err := dockerInfoRequest("networks", "")
	if err != nil {
		return nil, fmt.Errorf("inspect network %s: %v; list networks: %w", interfaceName, directErr, err)
	}

	networkIDs, err := dockerNetworkIDsForBridge(data, interfaceName)
	if err != nil {
		return nil, err
	}

	for _, networkID := range networkIDs {
		data, err = dockerInfoRequest("networks", networkID)
		if err != nil {
			continue
		}
		if identities, identityErr := pluginContainerIdentitiesFromNetwork(data); identityErr == nil {
			return identities, nil
		}
	}

	return nil, fmt.Errorf("no container found on Docker network for bridge %s", interfaceName)
}

func getPluginContainerIP(interfaceName string) (string, error) {
	identities, err := getPluginContainerIdentities(interfaceName)
	if err != nil {
		return "", err
	}
	return identities[0].IP, nil
}

type dockerPluginNetwork struct {
	ID         string            `json:"Id"`
	Name       string            `json:"Name"`
	Options    map[string]string `json:"Options"`
	Containers map[string]struct {
		IPv4Address string `json:"IPv4Address"`
		MacAddress  string `json:"MacAddress"`
	} `json:"Containers"`
}

func pluginContainerIPFromNetwork(data []byte) (string, error) {
	identities, err := pluginContainerIdentitiesFromNetwork(data)
	if err != nil {
		return "", err
	}
	return identities[0].IP, nil
}

func pluginContainerIdentitiesFromNetwork(data []byte) ([]pluginContainerIdentity, error) {
	var networkInfo dockerPluginNetwork
	if err := json.Unmarshal(data, &networkInfo); err != nil {
		return nil, err
	}

	identities := []pluginContainerIdentity{}
	for _, container := range networkInfo.Containers {
		if container.IPv4Address == "" {
			continue
		}
		ip := net.ParseIP(strings.SplitN(container.IPv4Address, "/", 2)[0])
		mac, err := net.ParseMAC(container.MacAddress)
		if ip == nil || ip.To4() == nil || err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
			return nil, errors.New("network container has an invalid IPv4 or MAC address")
		}
		identities = append(identities, pluginContainerIdentity{IP: ip.String(), MAC: mac.String()})
	}

	if len(identities) == 0 {
		return nil, errors.New("network has no attached container with an IPv4 address")
	}
	slices.SortFunc(identities, func(a, b pluginContainerIdentity) int {
		if ipOrder := strings.Compare(a.IP, b.IP); ipOrder != 0 {
			return ipOrder
		}
		return strings.Compare(a.MAC, b.MAC)
	})
	return identities, nil
}

func dockerNetworkIDsForBridge(data []byte, interfaceName string) ([]string, error) {
	var networks []dockerPluginNetwork
	if err := json.Unmarshal(data, &networks); err != nil {
		return nil, err
	}

	var networkIDs []string
	for _, network := range networks {
		if network.Options["com.docker.network.bridge.name"] != interfaceName {
			continue
		}
		if network.ID != "" {
			networkIDs = append(networkIDs, network.ID)
		} else if network.Name != "" {
			networkIDs = append(networkIDs, network.Name)
		}
	}

	if len(networkIDs) == 0 {
		return nil, fmt.Errorf("no Docker network uses bridge %s", interfaceName)
	}

	return networkIDs, nil
}

func restartExtension(composeFilePath string) bool {
	if composeFilePath == "" {
		//no-op
		return true
	}

	_, err := superdRequest("restart", url.Values{"compose_file": {composeFilePath}}, nil)
	if err != nil {
		return false
	}

	return true
}

func updateExtension(composeFilePath string) bool {
	_, err := superdRequest("update", url.Values{"compose_file": {composeFilePath}}, nil)
	if err != nil {
		return false
	}

	return true
}

func stopPlusExt(w http.ResponseWriter, r *http.Request) {
	name := ""
	err := json.NewDecoder(r.Body).Decode(&name)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	Configmtx.Lock()
	defer Configmtx.Unlock()

	for _, entry := range config.Plugins {
		if entry.Name == name && entry.Plus == true {
			if !stopExtension(entry.ComposeFilePath) {
				http.Error(w, "Failed to stop service", 400)
				return
			}
			return
		}
	}

	http.Error(w, "Plus extension not found: "+name, 404)
}

func startPlusExt(w http.ResponseWriter, r *http.Request) {
	name := ""
	err := json.NewDecoder(r.Body).Decode(&name)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	Configmtx.Lock()
	defer Configmtx.Unlock()

	for _, entry := range config.Plugins {
		if entry.Name == name && entry.Plus == true && entry.ComposeFilePath != "" && entry.Enabled == true {

			if extensionTokenSatisfied(entry) {
				if entry.GitURL != "" && !downloadPlusExtension(entry.GitURL) {
					fmt.Println("[-] Failed to update extension repo " + entry.GitURL)
				}
				if !updateExtension(entry.ComposeFilePath) {
					fmt.Println("[-] Failed to update extension " + entry.ComposeFilePath)
				}
			}

			if !runPluginStartWithNetworkPrepared(entry, func() bool {
				return startExtension(entry.ComposeFilePath)
			}) {
				http.Error(w, "Failed to start service", 400)
				return
			}
			applyPluginNetworkCapabilitiesRetry(entry)
			return
		}
	}

	http.Error(w, "Plus extension not found: "+name, 404)
}

func stopExtension(composeFilePath string) bool {
	if composeFilePath == "" {
		//if theres no custom compose path,
		// this is a built-in plugin in the superd compose file
		// and this call to stop is a no-op
		return true
	}

	_, err := superdRequest("stop", url.Values{"compose_file": {composeFilePath}}, nil)
	if err != nil {
		return false
	}

	return true
}

func updatePluginContainer(w http.ResponseWriter, r *http.Request) {
	name := trimLower(mux.Vars(r)["name"])

	Configmtx.Lock()
	var plugin PluginConfig
	found := false
	gitUser, gitSecret := "", ""
	for _, entry := range config.Plugins {
		if trimLower(entry.Name) == name && entry.Enabled {
			plugin = entry
			found = true
			gitUser, gitSecret = plusGitCreds(entry.GitURL)
			break
		}
	}
	Configmtx.Unlock()

	if !found || plugin.ComposeFilePath == "" {
		http.Error(w, "Not found", 404)
		return
	}
	if err := preparePluginNetworkCapabilities(plugin); err != nil {
		http.Error(w, "Failed to authorize plugin network: "+err.Error(), 500)
		return
	}

	//1. update the plugin source first so a changed compose is used for the pull
	gitChanged := false
	if plugin.GitURL != "" {
		gitOK := false
		if plugin.Plus {
			gitChanged, gitOK = downloadExtension(gitUser, gitSecret, plugin.GitURL, true, false)
		} else {
			gitChanged, gitOK = downloadExtension("", "", plugin.GitURL, false, false)
		}
		if !gitOK {
			http.Error(w, "git update failed", 502)
			return
		}
	}

	c := http.Client{Timeout: 15 * time.Minute}
	c.Transport = &http.Transport{
		Dial: func(network, addr string) (net.Conn, error) {
			return net.Dial("unix", SuperdSocketPath)
		},
	}
	defer c.CloseIdleConnections()

	params := url.Values{"compose_file": {plugin.ComposeFilePath}}
	if gitChanged {
		params.Set("force", "1")
	}
	req, _ := http.NewRequest(http.MethodPut, "http://localhost/update_container?"+params.Encode(), nil)
	resp, err := c.Do(req)
	if err != nil {
		http.Error(w, "update failed: "+err.Error(), 502)
		return
	}
	defer resp.Body.Close()

	data, _ := ioutil.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		http.Error(w, string(data), resp.StatusCode)
		return
	}

	var imageResult struct{ Updated bool }
	json.Unmarshal(data, &imageResult)
	applyPluginNetworkCapabilitiesRetry(plugin)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]bool{
		"Updated":      gitChanged || imageResult.Updated,
		"GitUpdated":   gitChanged,
		"ImageUpdated": imageResult.Updated,
	})
}

// take a plugin's compose project down: removes its containers and networks
func downExtension(composeFilePath string) bool {
	if composeFilePath == "" {
		return true
	}

	_, err := superdRequest("down", url.Values{"compose_file": {composeFilePath}}, nil)
	if err != nil {
		return false
	}

	return true
}

// remove container from docker
func removeExtension(composeFilePath string) bool {
	fmt.Println("!! removing plugin=", composeFilePath)

	if composeFilePath == "" {
		return true
	}

	_, err := superdRequest("remove", url.Values{"compose_file": {composeFilePath}}, nil)
	if err != nil {
		return false
	}

	return true
}

func stopExtensionServices() error {
	for _, entry := range config.Plugins {
		if entry.Enabled && entry.ComposeFilePath != "" {
			if !stopExtension(entry.ComposeFilePath) {
				return errors.New("Could not stop Extension at " + entry.ComposeFilePath)
			}
		}
	}
	return nil
}

func installPlus() error {
	for _, plugin := range gPlusExtensionDefaults {
		if !downloadPlusExtension(plugin.GitURL) {
			return errors.New("failed to download plugin " + plugin.GitURL)
		}
	}

	if !ghcrSuperdLogin() {
		//do not automatically fail, a source build could still work
		fmt.Println("failed to log into ghcr")
	}

	if err := startExtensionServicesWith(plusEnabledLocked(), slices.Clone(config.Plugins)); err != nil {
		fmt.Println("[i] some extensions failed to start:", err)
	}

	return nil
}

func startExtensionServices() error {
	Configmtx.Lock()
	plus := plusEnabledLocked()
	plugins := slices.Clone(config.Plugins)
	Configmtx.Unlock()
	return startExtensionServicesWith(plus, plugins)
}

func startExtensionServicesWith(plus bool, plugins []PluginConfig) error {
	extensionStartMtx.Lock()
	defer extensionStartMtx.Unlock()

	if plus {
		//log into GHCR for PLUS
		ghcrSuperdLogin()
	}

	//one broken plugin must not block the rest from starting
	failed := []string{}

	for _, entry := range plugins {
		if entry.ComposeFilePath != "" && entry.Enabled == true {
			if entry.Name == "PFW" && entry.Plus && (!extensionRequiresToken(entry) || plus) && !pfwProvisioned() {
				if !downloadPlusExtension(entry.GitURL) {
					fmt.Println("Could not download Extension " + entry.GitURL)
					failed = append(failed, entry.Name)
					continue
				}
			}
			started := runPluginStartWithNetworkPrepared(entry, func() bool {
				if entry.Plus == true && (!extensionRequiresToken(entry) || plus) {
					if !updateExtension(entry.ComposeFilePath) {
						fmt.Println("Could not update Extension at " + entry.ComposeFilePath)
					} else if entry.Name == "PFW" {
						if !restartExtension(entry.ComposeFilePath) {
							return startExtension(entry.ComposeFilePath)
						}
						return true
					}
				}
				return startExtension(entry.ComposeFilePath)
			})
			if !started {
				fmt.Println("Could not start Extension at " + entry.ComposeFilePath)
				failed = append(failed, entry.Name)
				continue
			}

			applyPluginNetworkCapabilitiesRetry(entry)
		}
	}

	if len(failed) > 0 {
		return errors.New("failed to start extensions: " + strings.Join(failed, ", "))
	}
	return nil
}

// Proxy a PUT to superd's privileged time-sync endpoint.
func timeSyncHandler(w http.ResponseWriter, r *http.Request) {
	c := http.Client{Transport: &http.Transport{
		Dial: func(_, _ string) (net.Conn, error) { return net.Dial("unix", SuperdSocketPath) },
	}}
	defer c.CloseIdleConnections()
	req, _ := http.NewRequest(http.MethodPut, "http://localhost/time/sync", nil)
	resp, err := c.Do(req)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	defer resp.Body.Close()
	SprbusPublish("system:time:sync", map[string]interface{}{"ip": remoteIP(r), "status": resp.StatusCode})
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

// SSH-key calls proxy to superd.
func authorizedKeysHandler(w http.ResponseWriter, r *http.Request) {
	body, _ := ioutil.ReadAll(r.Body)
	c := http.Client{Transport: &http.Transport{
		Dial: func(_, _ string) (net.Conn, error) { return net.Dial("unix", SuperdSocketPath) },
	}}
	defer c.CloseIdleConnections()
	req, _ := http.NewRequest(r.Method, "http://localhost/authorizedKeys", bytes.NewReader(body))
	resp, err := c.Do(req)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	defer resp.Body.Close()
	if r.Method == http.MethodPut {
		var keys []string
		_ = json.Unmarshal(body, &keys)
		event := map[string]interface{}{"ip": remoteIP(r), "count": len(keys), "status": resp.StatusCode}
		topic := "ssh:authorized_keys:added"
		if resp.StatusCode != 200 {
			topic = "ssh:authorized_keys:rejected"
		}
		SprbusPublish(topic, event)
	}
	w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

func callSuperdRestart(composePath string, target string) {
	c := http.Client{}
	c.Transport = &http.Transport{
		Dial: func(network, addr string) (net.Conn, error) {
			return net.Dial("unix", SuperdSocketPath)
		},
	}
	defer c.CloseIdleConnections()

	append := ""
	do_append := false
	params := url.Values{}

	if target != "" {
		params.Set("service", target)
		do_append = true
	}

	if composePath != "" {
		params.Set("compose_file", composePath)
		do_append = true
	}

	if do_append {
		append += "?" + params.Encode()
	}

	req, err := http.NewRequest(http.MethodPut, "http://localhost/restart"+append, nil)
	if err != nil {
		return
	}

	resp, err := c.Do(req)
	if err != nil {
		return
	}

	defer resp.Body.Close()
	_, err = ioutil.ReadAll(resp.Body)
}

func deleteDNSBucketForIP(ip string) {
	if ip == "" {
		return
	}

	go func() {
		c := http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				Dial: func(network, addr string) (net.Conn, error) {
					return net.DialTimeout("unix", DbSocketPath, 2*time.Second)
				},
			},
		}
		defer c.CloseIdleConnections()

		req, err := http.NewRequest(http.MethodDelete, "http://localhost/bucket/dns:serve:"+ip, nil)
		if err != nil {
			return
		}

		resp, err := c.Do(req)
		if err != nil {
			log.Println("[-] dns bucket cleanup failed for", ip, ":", err)
			return
		}
		defer resp.Body.Close()
		_, _ = ioutil.ReadAll(resp.Body)
	}()
}

func callWireguardDown() {
	c := http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			Dial: func(network, addr string) (net.Conn, error) {
				return net.DialTimeout("unix", WireguardSocketPath, 2*time.Second)
			},
		},
	}
	defer c.CloseIdleConnections()

	req, err := http.NewRequest(http.MethodPut, "http://localhost/down", nil)
	if err != nil {
		return
	}

	resp, err := c.Do(req)
	if err != nil {
		log.Println("[-] wireguard down failed:", err)
		return
	}
	defer resp.Body.Close()
	_, _ = ioutil.ReadAll(resp.Body)
}

// docker ps can infer service status
func callSuperdDockerPS(composePath string, target string) string {
	c := http.Client{}
	c.Transport = &http.Transport{
		Dial: func(network, addr string) (net.Conn, error) {
			return net.Dial("unix", SuperdSocketPath)
		},
	}
	defer c.CloseIdleConnections()

	append := ""
	do_append := false
	params := url.Values{}

	if target != "" {
		params.Set("service", target)
		do_append = true
	}

	if composePath != "" {
		params.Set("compose_file", composePath)
		do_append = true
	}

	if do_append {
		append += "?" + params.Encode()
	}

	req, err := http.NewRequest(http.MethodGet, "http://localhost/docker_ps"+append, nil)
	if err != nil {
		return ""
	}

	resp, err := c.Do(req)
	if err != nil {
		return ""
	}

	defer resp.Body.Close()
	outString := ""
	err = json.NewDecoder(resp.Body).Decode(&outString)
	if err == nil {
		return outString
	}
	return ""
}

func dockerPS(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("service")
	compose := r.URL.Query().Get("compose_file")

	//restart all containers
	out := callSuperdDockerPS(compose, target)
	if out == "" {
		http.Error(w, "Not found", 404)
	} else {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
	}

}

// mesh support
func updateMeshPluginPut(endpoint string, jsonValue []byte) {

	if !PluginEnabled("MESH") {
		return
	}

	req, err := http.NewRequest(http.MethodPut, "http://localhost/"+endpoint, bytes.NewBuffer(jsonValue))
	if err != nil {
		return
	}

	c := getMeshdClient()
	defer c.CloseIdleConnections()

	resp, err := c.Do(req)
	if err != nil {
		fmt.Println("meshd request failed", err, endpoint)
		return
	}

	defer resp.Body.Close()
	_, err = ioutil.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		fmt.Println("meshd request failed", resp.StatusCode, endpoint)
		return
	}

}

func deauthConnectedStation(MAC string) {
	devices := getDevicesJson()
	device, exists := devices[MAC]
	if exists {
		deauthStationAtIP(MAC, device.RecentIP)
	}
}

func deauthStationAtIP(MAC string, ip string) {
	if ip == "" {
		return
	}
	established_route_device := getRouteInterface(ip)
	if isAPVlan(established_route_device) {
		//okay, now we want to send a deauth command to this AP
		parts := strings.Split(established_route_device, ".")
		if len(parts) == 2 {
			iface := parts[0]
			RunHostapdCommandArray(iface, []string{"disassociate", MAC})
			RunHostapdCommandArray(iface, []string{"deauthenticate", MAC})
		}
	}
}

func updateMeshPluginConnect(event PSKAuthSuccess) {

	if !PluginEnabled("MESH") {
		return
	}

	if event.Router != "" {
		deauthConnectedStation(event.MAC)
	}

	jsonValue, _ := json.Marshal(event)
	go updateMeshPluginPut("stationConnect", jsonValue)
}

func updateMeshPluginConnectFailure(event PSKAuthFailure) {
	jsonValue, _ := json.Marshal(event)
	go updateMeshPluginPut("stationConnectFailure", jsonValue)
}

func updateMeshPluginDisconnect(event StationDisconnect) {
	jsonValue, _ := json.Marshal(event)
	go updateMeshPluginPut("stationDisconnect", jsonValue)
}

func updateMeshPluginPSKReload(devices map[string]DeviceEntry) {
	jsonValue, _ := json.Marshal(devices)
	go updateMeshPluginPut("syncDevices", jsonValue)
}

func updateMeshPluginGlobalSSID(SSID string) {
	jsonValue, _ := json.Marshal(SSID)
	go updateMeshPluginPut("setSSID", jsonValue)
}

// StationInfo represents the parsed hostapd station information
type StationInfo map[string]string

// LeafStations represents all stations from a leaf router
type LeafStations struct {
	LeafIP   string
	Stations map[string]StationInfo // MAC -> station info
	Error    string                 `json:",omitempty"`
}

// fetchAllLeafStations fetches station information from all leaf routers via mesh plugin
func fetchAllLeafStations() (map[string]LeafStations, error) {
	if !PluginEnabled("MESH") {
		return nil, nil
	}

	req, err := http.NewRequest(http.MethodGet, "http://localhost/allLeafStations", nil)
	if err != nil {
		return nil, err
	}

	c := getMeshdClient()
	defer c.CloseIdleConnections()

	resp, err := c.Do(req)
	if err != nil {
		fmt.Println("meshd request failed", err, "allLeafStations")
		return nil, err
	}

	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		fmt.Println("meshd request failed", resp.StatusCode, "allLeafStations")
		return nil, fmt.Errorf("meshd request failed with status %d", resp.StatusCode)
	}

	var result map[string]LeafStations
	err = json.NewDecoder(resp.Body).Decode(&result)
	if err != nil {
		return nil, err
	}

	return result, nil
}

func modifyCustomComposePaths(w http.ResponseWriter, r *http.Request) {
	Configmtx.Lock()
	defer Configmtx.Unlock()

	if r.Method == http.MethodGet {
		curList := []string{}
		data, err := ioutil.ReadFile(CustomComposeAllowPath)
		if err == nil {
			_ = json.Unmarshal(data, &curList)
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(curList)
		return
	}

	newList := []string{}
	err := json.NewDecoder(r.Body).Decode(&newList)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	file, _ := json.MarshalIndent(newList, "", " ")
	err = writeFileAtomic(CustomComposeAllowPath, file, 0600)
	if err != nil {
		log.Println("failed to write custom compose paths configuration", err)
		http.Error(w, err.Error(), 400)
		return
	}
}

func getRepoName(gitURL string) string {
	trimmedURL := strings.TrimSuffix(gitURL, ".git")
	repoName := filepath.Base(trimmedURL)
	if strings.Contains(repoName, "..") {
		return ""
	}
	return repoName
}

// Given a git URL, install a plugin. must be OTP auth'd.
func installUserPluginGitUrl(router *mux.Router, router_public *mux.Router) func(http.ResponseWriter, *http.Request) {
	return applyJwtOtpCheck(func(w http.ResponseWriter, r *http.Request) {
		Configmtx.Lock()
		defer Configmtx.Unlock()

		url := ""
		err := json.NewDecoder(r.Body).Decode(&url)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}

		repo := getRepoName(url)
		if repo == "" {
			http.Error(w, "Invalid url "+url, 400)
			return
		}

		//1. Git clone it to plugins/user/<>
		success := downloadUserExtension(url, true)
		if !success {
			http.Error(w, "Failed to install plugin", 400)
			return
		}

		//2. save and update routes
		saveConfigLocked()
		PluginRoutes(router, router_public)
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(config.Plugins)
	})
}

// Phase 1: Download plugin and return permissions info
func downloadUserPluginInfo(w http.ResponseWriter, r *http.Request) {
	gitURL := ""
	err := json.NewDecoder(r.Body).Decode(&gitURL)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	// Download the plugin without auto-config
	success := downloadUserExtension(gitURL, false)
	if !success {
		http.Error(w, "Failed to download plugin", 400)
		return
	}

	// Read the plugin.json from the downloaded plugin
	params := url.Values{}
	params.Set("git_url", gitURL)
	creds := GitOptions{"", "", false, false}
	jsonValue, _ := json.Marshal(creds)

	data, err := superdRequest("get_plugin_config", params, bytes.NewBuffer(jsonValue))
	if err != nil {
		http.Error(w, "Failed to read plugin configuration", 400)
		return
	}

	plugin := PluginConfig{}
	err = json.Unmarshal(data, &plugin)
	if err != nil {
		http.Error(w, "Invalid plugin configuration", 400)
		return
	}

	plugin.GitURL = gitURL
	info, err := pluginInstallInfo(plugin)
	if err != nil {
		http.Error(w, "Failed to check plugin runtime: "+err.Error(), http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(info)
}

// Phase 2: Complete plugin installation after user confirms permissions
func completeUserPluginInstall(router *mux.Router, router_public *mux.Router) func(http.ResponseWriter, *http.Request) {
	return applyJwtOtpCheck(func(w http.ResponseWriter, r *http.Request) {
		plugin := PluginConfig{}
		err := json.NewDecoder(r.Body).Decode(&plugin)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}

		Configmtx.Lock()

		if err := requirePluginRuntimeReady(plugin); err != nil {
			Configmtx.Unlock()
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}

		enableAfterPull := plugin.Enabled
		plugin.Enabled = false
		success := installUserPluginConfig(plugin)
		if !success {
			Configmtx.Unlock()
			http.Error(w, "Failed to install plugin", 400)
			return
		}

		saveConfigLocked()
		Configmtx.Unlock()

		if plugin.ComposeFilePath != "" && !updateExtension(plugin.ComposeFilePath) {
			http.Error(w, "Failed to download and verify plugin image; plugin left disabled", http.StatusBadGateway)
			return
		}

		Configmtx.Lock()
		for i := range config.Plugins {
			if config.Plugins[i].Name == plugin.Name {
				config.Plugins[i].Enabled = enableAfterPull
				break
			}
		}
		saveConfigLocked()
		PluginRoutes(router, router_public)
		plugins := append([]PluginConfig(nil), config.Plugins...)
		Configmtx.Unlock()

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(plugins)
	})
}

func installUserPluginConfig(plugin PluginConfig) bool {

	//should not be a Plus module
	if plugin.Plus != false {
		return false
	}

	found := false
	idx := -1
	oldComposeFilePath := plugin.ComposeFilePath
	for idx_, entry := range config.Plugins {
		idx = idx_
		if entry.Name == plugin.Name {
			found = true
			oldComposeFilePath = entry.ComposeFilePath
			break
		}
	}

	if !found {
		config.Plugins = append(config.Plugins, plugin)
	} else {
		if plugin.Enabled == false {
			//plugin is on longer enabled, send stop
			stopExtension(oldComposeFilePath)
		}
		config.Plugins[idx] = plugin
	}

	if plugin.InstallTokenPath != "" {
		cleanPath := filepath.Clean(plugin.InstallTokenPath)
		if !strings.HasPrefix(cleanPath, "/configs/plugins/") {
			log.Println("invalid InstallTokenPath")
			SprbusPublish("plugin:install:failure", map[string]string{"Name": plugin.Name, "GitURL": plugin.GitURL, "Reason": "Invalid InstallTokenPath, must start with /configs/plugins/"})
		} else {
			token, err := generateOrGetToken(plugin.Name+"-install-token", plugin.ScopedPaths)
			if err == nil {
				err = os.MkdirAll(filepath.Dir(cleanPath), os.ModePerm)
				if err != nil {
					SprbusPublish("plugin:install:failure", map[string]string{"Name": plugin.Name, "GitURL": plugin.GitURL, "Reason": "Failed to make path for API token for plugin"})
				}
				err = writeFileAtomic(cleanPath, []byte(token.Token), 0600)
				if err == nil {
					SprbusPublish("plugin:install:status", map[string]string{"Name": plugin.Name, "GitURL": plugin.GitURL, "Reason": "Installed API token"})
				} else {
					SprbusPublish("plugin:install:failure", map[string]string{"Name": plugin.Name, "GitURL": plugin.GitURL, "Reason": "Failed to write API token for plugin"})
				}
			} else {
				log.Println("Failed to generate token for plugin")
				SprbusPublish("plugin:install:failure", map[string]string{"Name": plugin.Name, "GitURL": plugin.GitURL, "Reason": "Failed to generate API token for plugin"})
			}
		}

	}

	// update custom compose allow list
	curList := []string{}
	data, err := ioutil.ReadFile(CustomComposeAllowPath)
	if err == nil {
		_ = json.Unmarshal(data, &curList)

		for _, entry := range curList {
			if entry == plugin.ComposeFilePath {
				SprbusPublish("plugin:install:status", map[string]string{"GitURL": plugin.GitURL, "Reason": "Already in compose whitelist"})
				return true
			}
		}
	}

	//add ComposeFilePath to whitelist
	curList = append(curList, plugin.ComposeFilePath)
	file, _ := json.MarshalIndent(curList, "", " ")
	err = writeFileAtomic(CustomComposeAllowPath, file, 0600)
	if err != nil {
		log.Println("failed to write custom compose paths configuration", err)
		SprbusPublish("plugin:install:failure", map[string]string{"GitURL": plugin.GitURL, "Reason": "Failed to add compose file to whitelist"})
	}

	SprbusPublish("plugin:install:status", map[string]string{"GitURL": plugin.GitURL, "Reason": "Added to compose whitelist"})
	return true
}

// for future consideration
func WebSocketPluginHandler(config PluginConfig) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {

		// Perform the WebSocket upgrade
		var upgrader = websocket.Upgrader{
			ReadBufferSize:  1024,
			WriteBufferSize: 1024,
			CheckOrigin:     websocketRequestOriginAllowed,
		}
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		defer c.Close()

		//for the plugin proxy, we dont check otp
		if !authWebsocket(r, c, true) {
			return
		}

		rest := mux.Vars(r)["rest"]
		targetURL := "ws://127.0.0.1/" + rest

		dialer := websocket.Dialer{
			NetDial: func(network, addr string) (net.Conn, error) {
				return net.Dial("unix", config.UnixPath)
			},
		}

		// Perform the WebSocket handshake with the target
		targetConn, _, err := dialer.Dial(targetURL, nil)
		if err != nil {
			c.WriteMessage(websocket.TextMessage, []byte("Failed to connect to plugin"))
			return
		}
		defer targetConn.Close()

		// Start proxying WebSocket messages
		errc := make(chan error, 2)
		go proxyWebSocket(targetConn, c, errc)
		go proxyWebSocket(c, targetConn, errc)
		<-errc
	}
}

func proxyWebSocket(dst, src *websocket.Conn, errc chan error) {
	for {
		messageType, p, err := src.ReadMessage()
		if err != nil {
			errc <- err
			return
		}
		err = dst.WriteMessage(messageType, p)
		if err != nil {
			errc <- err
			return
		}
	}
}
