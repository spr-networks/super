package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/ioutil"
	logStd "log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/mux"

	"github.com/PaesslerAG/gval"
	"github.com/PaesslerAG/jsonpath"

	"github.com/google/uuid"

	"github.com/fsnotify/fsnotify"
	"github.com/spr-networks/spr-apns-proxy"
)

//https://www.ietf.org/archive/id/draft-goessner-dispatch-jsonpath-00.html
//https://goessner.net/articles/JsonPath/

var AlertSettingsmtx sync.RWMutex

var AlertSettingsFile = TEST_PREFIX + "/configs/base/alerts.json"
var AlertDevicesFile = TEST_PREFIX + "/configs/base/alert_devices.json"
var MobileProxySettingsFile = TEST_PREFIX + "/configs/base/alert_proxy.json"
var gAlertTopicPrefix = "alerts:"
var gDebugPrintAlert = false
var gCrashdumpDirectory = "/coredump/"

type Alert struct {
	Topic string
	Info  map[string]interface{}
}

type MobileAlertProxySettings struct {
	Disabled   bool
	APNSDomain string
}

type AlertSetting struct {
	TopicPrefix string
	MatchAnyOne bool //when true, only one condition has to match. when false, all have to match
	InvertRule  bool //when true, inverts the match conditions
	Conditions  []ConditionEntry
	Actions     []ActionConfig
	Name        string
	Disabled    bool
	RuleId      string
}

// conditions can stack onto the same event,
type ConditionEntry struct {
	JPath string //json path to event (gval+jsonpath)
}

// actions to take can stack
type ActionConfig struct {
	SendNotification bool   //alerts can send immediate notifications
	StoreAlert       bool   //alerts can also be stored without notifying
	StoreTopicSuffix string `json:"BucketSuffix,omitempty"`
	MessageTitle     string `json:"MessageTitle,omitempty"`
	MessageBody      string `json:"MessageBody,omitempty"`
	NotificationType string `json:"NotificationType,omitempty"`
	ActionType       string `json:"ActionType,omitempty"`
	GrabEvent        bool
	GrabValues       bool
	GrabFields       []string `json:"GrabFields,omitempty"`
}

func (a *AlertSetting) Validate() error {
	if a.TopicPrefix == "" {
		return fmt.Errorf("TopicPrefix cannot be empty")
	}

	for _, condition := range a.Conditions {
		if err := condition.Validate(); err != nil {
			return fmt.Errorf("Invalid condition: %v", err)
		}
	}

	if len(a.Actions) == 0 {
		return fmt.Errorf("At least one ActionConfig is required")
	}

	for _, action := range a.Actions {
		if err := action.Validate(); err != nil {
			return fmt.Errorf("Invalid action: %v", err)
		}
	}

	if a.Name == "" {
		return fmt.Errorf("Name cannot be empty")
	}

	return nil
}

func (entry *ConditionEntry) Validate() error {
	if len(entry.JPath) == 0 {
		return errors.New("JPath cannot be empty")
	}

	//make sure it compiles
	builder := gval.Full(jsonpath.PlaceholderExtension())
	_, err := builder.NewEvaluable(entry.JPath)
	if err != nil {
		return err
	}

	return nil
}

func (action *ActionConfig) Validate() error {
	// validate StoreTopicSuffix

	// ... (implement logic for validating StoreTopicSuffix)

	// validate ActionType

	// ... (implement logic for validating ActionType)

	// Attempt to compile regex patterns
	for _, field := range action.GrabFields {
		if isRegexp(field) {
			_, err := regexp.Compile(field)
			if err != nil {
				return err
			}
		}
	}

	return nil
}

var gAlertsConfig = []AlertSetting{}

func loadAlertsConfig() {
	//assumes lock is held
	data, err := ioutil.ReadFile(AlertSettingsFile)
	if err != nil {
		log.Println(err)
	} else {
		loaded := []AlertSetting{}
		err = json.Unmarshal(data, &loaded)
		if err != nil {
			log.Println(err)
		} else {
			gAlertsConfig = loaded
		}
	}
}

func cloneAlertSettings(settings []AlertSetting) []AlertSetting {
	out := make([]AlertSetting, len(settings))
	for i, setting := range settings {
		out[i] = setting
		out[i].Conditions = slices.Clone(setting.Conditions)
		out[i].Actions = slices.Clone(setting.Actions)
		for j := range out[i].Actions {
			out[i].Actions[j].GrabFields = slices.Clone(out[i].Actions[j].GrabFields)
		}
	}
	return out
}

func saveAlertsConfig() {
	//assumes lock is held
	file, _ := json.MarshalIndent(gAlertsConfig, "", " ")
	err := writeFileAtomic(AlertSettingsFile, file, 0600)
	if err != nil {
		log.Fatal(err)
	}
}

func getAlertSettings(w http.ResponseWriter, r *http.Request) {
	AlertSettingsmtx.Lock()
	defer AlertSettingsmtx.Unlock()

	loadAlertsConfig()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(gAlertsConfig)
}

func modifyAlertSettings(w http.ResponseWriter, r *http.Request) {
	AlertSettingsmtx.Lock()
	defer AlertSettingsmtx.Unlock()

	loadAlertsConfig()

	vars := mux.Vars(r)
	indexStr, index_ok := vars["index"]
	index := 0

	if index_ok {
		val, err := strconv.Atoi(indexStr)
		if err != nil {
			http.Error(w, "invalid index", 400)
			return
		}

		index = val
		if index < 0 || index >= len(gAlertsConfig) {
			http.Error(w, "invalid index", 400)
			return
		}
	}

	setting := AlertSetting{}
	if r.Method == http.MethodPut {
		err := json.NewDecoder(r.Body).Decode(&setting)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}

		// validate
		err = setting.Validate()
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}

	// delete, update, append
	if r.Method == http.MethodDelete {
		gAlertsConfig = append(gAlertsConfig[:index], gAlertsConfig[index+1:]...)
	} else if index_ok {
		//copy over old rule id
		setting.RuleId = gAlertsConfig[index].RuleId
		gAlertsConfig[index] = setting
	} else {
		setting.RuleId = uuid.New().String()
		gAlertsConfig = append(gAlertsConfig, setting)
	}

	saveAlertsConfig()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(gAlertsConfig)
}

// AlertDevices
type AlertDevice struct {
	DeviceId    string
	DeviceToken string
	PublicKey   string
	LastActive  time.Time
}

func (a *AlertDevice) Validate() error {
	// iOS: "FCDBD8EF-62FC-4ECB-B2F5-92C9E79AC7F9"
	// Android: "dd96dec43fb81c97"
	validId := regexp.MustCompile(`^[0-9a-fA-F\-]{36}$`).MatchString
	if !validId(a.DeviceId) {
		return fmt.Errorf("Invalid DeviceId")
	}

	validToken := regexp.MustCompile(`^[0-9a-fA-F]{64}$`).MatchString
	if !validToken(a.DeviceToken) {
		return fmt.Errorf("Invalid DeviceToken")
	}

	block, _ := pem.Decode([]byte(a.PublicKey))
	if block == nil {
		return fmt.Errorf("Invalid PublicKey")
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return fmt.Errorf("Invalid PublicKey")
	}
	if _, ok := key.(*rsa.PublicKey); !ok {
		return fmt.Errorf("Invalid PublicKey")
	}

	return nil
}

var AlertDevicesmtx sync.RWMutex
var gAlertDevices = []AlertDevice{}

var gAlertDevicesLoaded time.Time

func loadAlertDevices() {
	if !gAlertDevicesLoaded.IsZero() && time.Since(gAlertDevicesLoaded) < 10*time.Second {
		return
	}
	data, err := ioutil.ReadFile(AlertDevicesFile)
	if err == nil {
		err = json.Unmarshal(data, &gAlertDevices)
		if err != nil {
			log.Println(err)
			return
		}
		gAlertDevicesLoaded = time.Now()
	}
}

func saveAlertDevices() {
	//assumes lock is held
	file, _ := json.MarshalIndent(gAlertDevices, "", " ")
	err := writeFileAtomic(AlertDevicesFile, file, 0600)
	if err != nil {
		log.Fatal(err)
	}
}

func registerAlertDevice(w http.ResponseWriter, r *http.Request) {
	AlertDevicesmtx.Lock()
	defer AlertDevicesmtx.Unlock()

	loadAlertDevices()

	if r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(gAlertDevices)
		return
	}

	setting := AlertDevice{}
	if r.Method == http.MethodPut {
		err := json.NewDecoder(r.Body).Decode(&setting)
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}

		// validate
		err = setting.Validate()
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	}

	index := -1
	for i, entry := range gAlertDevices {
		//TODO also have a id for the device here
		if entry.DeviceId == setting.DeviceId {
			index = i
			break
		}
	}

	if index == -1 && r.Method == http.MethodDelete {
		http.Error(w, "Invalid DeviceId", 400)
		return
	}

	setting.LastActive = time.Now()

	// delete, update, append
	if r.Method == http.MethodDelete {
		gAlertDevices = append(gAlertDevices[:index], gAlertDevices[index+1:]...)
	} else if index >= 0 {
		gAlertDevices[index] = setting
	} else {
		gAlertDevices = append(gAlertDevices, setting)
	}

	saveAlertDevices()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(gAlertDevices)
}

// NOTE only for testing, can remove this later
func testSendAlertDevice(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut {
		http.Error(w, "Invalid method", 400)
		return
	}

	vars := mux.Vars(r)
	deviceToken, deviceToken_ok := vars["deviceToken"]

	if !deviceToken_ok {
		http.Error(w, "Invalid deviceToken", 400)
		return
	}

	alert := apnsproxy.APNSAlert{}
	err := json.NewDecoder(r.Body).Decode(&alert)

	if alert.Title == "" {
		http.Error(w, "Missing title", 400)
		return
	}

	if alert.Body == "" {
		http.Error(w, "Missing body", 400)
		return
	}

	bytes, err := json.Marshal(alert)
	if err != nil {
		log.Println("invalid json for alert", err)
		return
	}

	// note title will be within the json body
	err = sendDeviceAlertByToken(deviceToken, alert.Title, string(bytes))
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	//TODO return ok

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(alert)
}

var gMobileAlertProxySettings = MobileAlertProxySettings{}

var gMobileProxySettingsLoaded time.Time

func loadMobileProxySettings() {
	//assumes lock is held
	if !gMobileProxySettingsLoaded.IsZero() && time.Since(gMobileProxySettingsLoaded) < 10*time.Second {
		return
	}
	data, err := ioutil.ReadFile(MobileProxySettingsFile)
	if err != nil {
		log.Println(err)
	} else {
		err = json.Unmarshal(data, &gMobileAlertProxySettings)
		if err != nil {
			log.Println(err)
			return
		}
		gMobileProxySettingsLoaded = time.Now()
	}
}

func saveMobileProxySettings() {
	//assumes lock is held
	file, _ := json.MarshalIndent(gMobileAlertProxySettings, "", " ")
	err := writeFileAtomic(MobileProxySettingsFile, file, 0600)
	if err != nil {
		log.Fatal(err)
	}
}

var ProxySettingsmtx sync.RWMutex

func alertsMobileProxySettings(w http.ResponseWriter, r *http.Request) {
	ProxySettingsmtx.Lock()
	defer ProxySettingsmtx.Unlock()

	if r.Method == http.MethodGet {
		loadMobileProxySettings()
	} else {
		setting := MobileAlertProxySettings{}
		err := json.NewDecoder(r.Body).Decode(&setting)
		if err == nil {
			gMobileAlertProxySettings = setting
			saveMobileProxySettings()
		} else {
			http.Error(w, err.Error(), 400)
			return
		}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(gMobileAlertProxySettings)
}

func currentMobileProxySettings() MobileAlertProxySettings {
	ProxySettingsmtx.Lock()
	defer ProxySettingsmtx.Unlock()
	loadMobileProxySettings()
	return gMobileAlertProxySettings
}

func APNSNotify(msg_type string, data string) {
	AlertDevicesmtx.Lock()
	loadAlertDevices()

	//cleanup devices not active in the last month
	devices := []AlertDevice{}
	for _, entry := range gAlertDevices {
		if entry.LastActive.After(time.Now().AddDate(0, -1, 0)) {
			devices = append(devices, entry)
		}
	}

	if len(devices) != len(gAlertDevices) {
		gAlertDevices = slices.Clone(devices)
		saveAlertDevices()
	}
	AlertDevicesmtx.Unlock()

	settings := currentMobileProxySettings()
	for _, entry := range devices {
		err := sendDeviceAlert(entry, settings, msg_type, data)
		if err != nil {
			log.Println("Failed to send event", err, "to", entry.DeviceId)
		}
	}
}

func sendDeviceAlertByToken(deviceToken string, title string, message string) error {
	/*
			   deviceToken is stored here:
			   /configs/base/alert_devices.json

			   fetch the .PublicKey for the device, set as .EncryptedData

		       the device will also have a .LastActive set, see struct
		       checks if device have logged in within 1 month
	*/
	AlertDevicesmtx.Lock()
	loadAlertDevices()

	device := AlertDevice{}
	found := false
	for _, entry := range gAlertDevices {
		//TODO also have a id for the device here
		if entry.DeviceToken == deviceToken {
			device = entry
			found = true
			break
		}
	}
	AlertDevicesmtx.Unlock()

	if !found {
		return fmt.Errorf("could not find device %s", deviceToken)
	}
	return sendDeviceAlert(device, currentMobileProxySettings(), title, message)
}

/*
NOTE if device have a PublicKey title is ignored and message need to be a
json blob of alert, example: {Title: "", Body: ""}
PLAIN category is not used.
*/
func sendDeviceAlert(device AlertDevice, settings MobileAlertProxySettings, title string, message string) error {
	if settings.Disabled {
		//disabled, do not send
		return nil
	}

	//TODO read from settings, will change to https://notifications.supernetworks.org
	proxyUrl := "https://notifications.supernetworks.org"
	//grab APNSDomain when enabled
	if settings.APNSDomain != "" {
		proxyUrl = settings.APNSDomain
	}

	if device.DeviceId == "" {
		return fmt.Errorf("Invalid deviceToken")
	}

	var apns apnsproxy.APNS

	if device.PublicKey == "" {
		apns = apnsproxy.APNS{
			Aps: apnsproxy.APNSAps{
				Category: "PLAIN", //used for testing
				Alert: &apnsproxy.APNSAlert{
					Title: title,
					Body:  message,
				},
			},
		}
	} else {
		//NOTE we encrypt the json data here to be able to set more stuff in the future
		//message is already json string of data to send
		jsonValue := message

		pubPem, _ := pem.Decode([]byte(device.PublicKey))
		if pubPem == nil {
			return fmt.Errorf("invalid pubkey for device")
		}
		parsedKey, err := x509.ParsePKIXPublicKey(pubPem.Bytes)
		if err != nil {
			return fmt.Errorf("invalid pubkey for device")
		}

		var pubKey *rsa.PublicKey
		pubKey, ok := parsedKey.(*rsa.PublicKey)
		if !ok {
			return fmt.Errorf("invalid pubkey for device")
		}

		if max := pubKey.Size() - 11; len(jsonValue) > max {
			return fmt.Errorf("alert payload %dB exceeds RSA capacity %dB for device %s; skipped", len(jsonValue), max, device.DeviceId)
		}

		dataRaw, err := rsa.EncryptPKCS1v15(rand.Reader, pubKey, []byte(jsonValue))
		if err != nil {
			return err
		}

		data := base64.StdEncoding.EncodeToString([]byte(dataRaw))

		apns = apnsproxy.APNS{
			EncryptedData: data,
		}
	}

	return apnsproxy.SendProxyNotification(proxyUrl, device.DeviceToken, apns)
}

func grabReflectOld(fields []string, event interface{}) map[string]interface{} {
	newEvent := map[string]interface{}{}
	v := reflect.ValueOf(&event).Elem()
	for _, field := range fields {
		// Get the field by name
		fieldValue := v.FieldByName(field)
		// Check if the field exists
		if fieldValue.IsValid() {
			// Add the field to the newEvent map
			newEvent[field] = fieldValue.Interface()
		}
	}
	return newEvent
}

func isRegexp(field string) bool {
	return strings.HasPrefix(field, "/") && strings.HasSuffix(field, "/")
}

func grabReflect(fields []string, event interface{}) map[string]interface{} {
	newEvent := map[string]interface{}{}
	v := reflect.ValueOf(event)

	if v.Kind() == reflect.Ptr {
		v = v.Elem()
	}

	var patterns []*regexp.Regexp
	for _, field := range fields {
		if !isRegexp(field) {
			continue
		}
		pattern, err := regexp.Compile(field)
		if err != nil {
			continue
		}
		patterns = append(patterns, pattern)
	}

	if v.Kind() == reflect.Map {
		for _, keyValue := range v.MapKeys() {
			key := keyValue.String()
			for _, pattern := range patterns {
				if pattern.MatchString(key) {
					newEvent[key] = v.MapIndex(keyValue).Interface()
					continue
				}
			}

			for _, field := range fields {
				if !isRegexp(field) && key == field {
					newEvent[key] = v.MapIndex(keyValue).Interface()
				}
			}
		}
		return newEvent
	} else if v.Kind() != reflect.Struct {
		fmt.Println("[-] Unexpected event kind", v.Kind())
		log.Println("[-] Unexpected event kind", v.Kind())
		return newEvent
	}

	for i := 0; i < v.NumField(); i++ {
		fieldValue := v.Field(i)
		fieldType := v.Type().Field(i)

		//check regex fields
		for _, pattern := range patterns {
			if pattern.MatchString(fieldType.Name) {
				newEvent[fieldType.Name] = fieldValue.Interface()
				continue
			}
		}

		//check the rest
		for _, field := range fields {
			if !isRegexp(field) && fieldType.Name == field {
				newEvent[fieldType.Name] = fieldValue.Interface()
			}
		}
	}

	return newEvent
}

func processAction(notifyChan chan<- Alert, storeChan chan<- Alert, event_topic string, event interface{}, action ActionConfig, values []interface{}, RuleId string) {
	if gDebugPrintAlert {
		fmt.Println("=== event ===")
		fmt.Printf("%+v\n", event)
		fmt.Println("=== action ===")
		fmt.Printf("%+v\n", action)
		fmt.Println("=== values ===")
		fmt.Printf("%+v\n", values)
		fmt.Println("--- --- ---")
	}

	topic := "alert:" + event_topic + ":" + action.StoreTopicSuffix
	Info := map[string]interface{}{}

	Info["Topic"] = event_topic
	Info["RuleId"] = RuleId

	if action.NotificationType != "" {
		Info["NotificationType"] = action.NotificationType
	}

	if action.MessageTitle != "" {
		Info["Title"] = action.MessageTitle
	}
	if action.MessageBody != "" {
		Info["Body"] = action.MessageBody
	}

	if action.GrabEvent {
		if len(action.GrabFields) != 0 {
			Info["Event"] = grabReflect(action.GrabFields, event)
		} else {
			Info["Event"] = event
		}
	}

	if action.GrabValues {
		Info["Values"] = values
	}

	Info["State"] = ""

	alert := Alert{Topic: topic, Info: Info}

	if action.SendNotification {
		notifyChan <- alert
	}

	if action.StoreAlert {
		storeChan <- alert
	}

}

func isEmpty(x interface{}) bool {
	if x == nil {
		return true
	}

	v := reflect.ValueOf(x)
	switch v.Kind() {
	case reflect.Slice, reflect.Array, reflect.Map:
		return v.Len() == 0
	case reflect.String:
		return v.Len() == 0
	default:
		// for other types, return false
		return false
	}
}

func matchEventCondition(event interface{}, condition ConditionEntry) (error, bool, interface{}) {
	builder := gval.Full(jsonpath.PlaceholderExtension())

	path, err := builder.NewEvaluable(condition.JPath)
	if err != nil {
		return err, false, nil
	}

	value, err := path(context.Background(), event)
	if err != nil {
		return err, false, nil
	}

	return nil, !isEmpty(value), value
}

type Event struct {
	data interface{}
}

// anyAlertRuleMatches reports whether an enabled alert rule's prefix matches
// the topic, so an event with no interested rule can skip decoding entirely.
func anyAlertRuleMatches(topic string) bool {
	AlertSettingsmtx.RLock()
	defer AlertSettingsmtx.RUnlock()
	for _, rule := range gAlertsConfig {
		if !rule.Disabled && strings.HasPrefix(topic, rule.TopicPrefix) {
			return true
		}
	}
	return false
}

func processEventAlerts(notifyChan chan<- Alert, storeChan chan<- Alert, topic string, event interface{}) {
	AlertSettingsmtx.RLock()
	rules := cloneAlertSettings(gAlertsConfig)
	AlertSettingsmtx.RUnlock()

	for _, rule := range rules {
		if rule.Disabled {
			continue
		}
		if strings.HasPrefix(topic, rule.TopicPrefix) {
			values := []interface{}{}
			for _, condition := range rule.Conditions {
				err, matched, value := matchEventCondition([]interface{}{event}, condition)
				if err != nil {
					log.Println("failed to build match condition", err, condition)
					continue
				}

				if matched {
					values = append(values, value)
					if rule.MatchAnyOne {
						//dont need to match all, just one, abort
						break
					}
				}
			}

			satisfied := (len(values) == len(rule.Conditions)) || (rule.MatchAnyOne && len(values) > 0)

			if rule.InvertRule {
				satisfied = !satisfied
			}

			//if there are no conditions, assume we match on the topic alone.
			if len(rule.Conditions) == 0 {
				satisfied = true
			}

			if satisfied {
				for _, action := range rule.Actions {
					processAction(notifyChan, storeChan, topic, event, action, values, rule.RuleId)
				}
			}
		}
	}
}

func dispatchEventAlerts(notifyChan chan<- Alert, storeChan chan<- Alert, topic string, event interface{}) {
	go processEventAlerts(notifyChan, storeChan, topic, event)
}

func AlertsRunEventListener() {
	var wg sync.WaitGroup
	AlertSettingsmtx.Lock()
	loadAlertsConfig()
	AlertSettingsmtx.Unlock()

	log.Printf("alert settings: %v alert rules loaded\n", len(gAlertsConfig))

	notifyChan := make(chan Alert)
	storeChan := make(chan Alert)

	doNotify := func(ch <-chan Alert) {
		defer wg.Done()
		for message := range ch {
			WSNotifyValue(message.Topic, message.Info)
		}
	}

	doStore := func(ch <-chan Alert) {
		defer wg.Done()
		for message := range ch {
			SprbusPublish(message.Topic, message.Info)
		}
	}

	wg.Add(1)
	go doNotify(notifyChan)
	wg.Add(1)
	go doStore(storeChan)

	busEvent := func(topic string, raw []byte) {
		//decide from the topic alone whether anything consumes this event,
		//so unconsumed bus traffic costs no json decoding at all
		wantUI := strings.HasPrefix(topic, "wifi:auth") || strings.HasPrefix(topic, "plugin:") || strings.HasPrefix(topic, "classify:result")
		wantWS := WSHasWildcardListener()
		wantAlert := anyAlertRuleMatches(topic)

		if !wantUI && !wantWS && !wantAlert {
			return
		}

		var msg struct {
			Value string `json:"value"`
		}
		if err := json.Unmarshal(raw, &msg); err != nil {
			log.Println("failed to decode eventbus json:", err)
			return
		}

		var data map[string]interface{}
		if err := json.Unmarshal([]byte(msg.Value), &data); err != nil {
			log.Println("failed to decode eventbus json:", err)
			return
		}

		if wantWS {
			WSNotifyWildcardListeners(topic, data)
		}

		if wantUI {
			WSNotifyValue(topic, data)
		}

		if wantAlert {
			dispatchEventAlerts(notifyChan, storeChan, topic, data)
		}
	}

	// wait for the in-process sprbus server to start
	for i := 0; i < 40 && gSprbusServer == nil; i++ {
		time.Sleep(time.Second / 4)
	}

	if gSprbusServer == nil {
		logStd.Println("sprbus server unavailable, alerts listener exiting")
		close(notifyChan)
		close(storeChan)
		wg.Wait()
		return
	}

	//subscribe in-process: no socket round trip for our own events
	gSprbusServer.HandleEventRaw("", busEvent)
	select {}
}

type CrashEvent struct {
	Filename string
}

func collectCrashes() {
	if _, err := os.Stat(gCrashdumpDirectory); os.IsNotExist(err) {
		log.Errorf("directory does not exist: %s", gCrashdumpDirectory)
		return
	}

	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		log.Errorf("failed to create watcher: %v", err)
		return
	}
	defer watcher.Close()

	if err := watcher.Add(gCrashdumpDirectory); err != nil {
		log.Errorf("failed to watch directory %s: %v", gCrashdumpDirectory, err)
		return
	}

	defer watcher.Close()
	for {
		select {
		case event := <-watcher.Events:
			if event.Op&fsnotify.Create == fsnotify.Create {
				SprbusPublish("crashlog:event", CrashEvent{event.Name})
			}
		case err := <-watcher.Errors:
			log.Printf("Error: %v", err)
		}
	}
}

func downloadCrash(w http.ResponseWriter, r *http.Request) {
	filename := mux.Vars(r)["name"]

	crashFilePath := gCrashdumpDirectory + "/" + filename
	// verify
	absPath := filepath.Dir(filepath.Clean(crashFilePath))
	_, err := os.Stat(crashFilePath)
	if absPath != gCrashdumpDirectory || err != nil {
		http.Error(w, "Invalid crashdump name", 400)
		return
	}

	http.ServeFile(w, r, crashFilePath)
}
