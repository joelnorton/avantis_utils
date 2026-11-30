package main

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joelnorton/avantis_utils/internal/clickrate"
)

const (
	serverPort = 9352
	micCount   = 8

	tapRateDuration  = 5 * time.Second
	tapRateLocation  = "fx.rack.0.tl"
	tapRateThreshold = 0.1

	// Countdown trigger thresholds. The monitor fires the play transport when
	// the countdown reaches 1:11 and recalls a scene when it reaches 3:30.
	countdownPlayTriggerSeconds  = 71
	countdownSceneTriggerSeconds = 210
)

const (
	// postServicePresentation is the presentation that should trigger a
	// different scene than the countdown one.
	postServicePresentation = "Post-Service Slides"
)

// videoCountdownPresentations are the ProPresenter presentations whose video
// countdown timer is watched and shown on the UI. When one of these is current,
// the timer is parsed and the countdown triggers (scene at 3:30, transport Play
// at 1:11) are armed/fired.
var videoCountdownPresentations = []string{
	"Countdown Video",
	"Epic News and Bumper",
}

// isVideoCountdownPresentation reports whether the presentation name is one of
// the video countdown presentations.
func isVideoCountdownPresentation(name string) bool {
	name = strings.TrimSpace(name)
	for _, p := range videoCountdownPresentations {
		if strings.EqualFold(name, p) {
			return true
		}
	}
	return false
}

//go:embed templates/index.html
var indexHTML string

var indexTemplate = template.Must(template.New("index").Parse(indexHTML))

// pageData is what the display page renders. Mics is embedded so the mic grid
// keeps the same .Mic field it had before.
type pageData struct {
	Mics
	Devices             []clickrate.Device
	TapRate             *TapRateResult
	TapError            string
	DeviceError         string
	SelectedDeviceIndex int
	Countdown           CountdownView
}

// CountdownView is a snapshot of the ProPresenter countdown monitor state.
type CountdownView struct {
	Enabled    bool
	InVideo    bool
	TimerValue string
}

// micServer holds the state rendered by the display.
type micServer struct {
	mu        sync.Mutex
	mics      Mics
	client    *http.Client
	proCfg    APIConfig
	mixingCfg APIConfig

	tapRate   *TapRateResult
	tapError  string
	measuring bool

	selectedDeviceIndex  int
	defaultSoundSource   string
	countdownState       *CountdownState
	lastPresentationName string
	avantisServer        string
	tempoMode            string
	avantisMidiChannel   int
	countdownScene       int
	countdownSceneBank   int

	// postServiceScene is the scene recalled when the "Post-Service Slides"
	// presentation appears.
	postServiceScene int
}

func newMicServer(client *http.Client, mics Mics, proCfg, mixingCfg APIConfig, defaultSoundSource string, countdownState *CountdownState, avantisServer string, tempoMode string, avantisMidiChannel int, countdownScene int, countdownSceneBank int, postServiceScene int) *micServer {
	return &micServer{
		mics:                mics,
		client:              client,
		proCfg:              proCfg,
		mixingCfg:           mixingCfg,
		selectedDeviceIndex: -1,
		defaultSoundSource:  defaultSoundSource,
		countdownState:      countdownState,
		avantisServer:       avantisServer,
		tempoMode:           tempoMode,
		avantisMidiChannel:  avantisMidiChannel,
		countdownScene:      countdownScene,
		countdownSceneBank:  countdownSceneBank,
		postServiceScene:    postServiceScene,
	}
}

func (s *micServer) index(w http.ResponseWriter, r *http.Request) {
	devices, deviceErr := clickrate.Devices()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.selectedDeviceIndex == -1 && s.defaultSoundSource != "" {
		trimmedSource := strings.TrimSpace(s.defaultSoundSource)
		for _, dev := range devices {
			if strings.TrimSpace(dev.Name) == trimmedSource {
				s.selectedDeviceIndex = dev.Index
				break
			}
		}
	}

	cd := CountdownView{}
	if s.countdownState != nil {
		s.countdownState.mutex.Lock()
		cd = CountdownView{Enabled: s.countdownState.enabled, InVideo: s.countdownState.inVideo, TimerValue: s.countdownState.timerValue}
		s.countdownState.mutex.Unlock()
	}

	data := pageData{
		Mics:                s.mics,
		Devices:             devices,
		TapRate:             s.tapRate,
		TapError:            s.tapError,
		SelectedDeviceIndex: s.selectedDeviceIndex,
		Countdown:           cd,
	}
	if deviceErr != nil {
		data.DeviceError = "listing capture devices: " + deviceErr.Error()
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := indexTemplate.Execute(w, data); err != nil {
		log.Printf("render index: %v", err)
	}
}

func (s *micServer) toggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	idx, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/toggle/"))
	if err != nil || idx < 0 || idx >= len(s.mics.Mic) {
		http.NotFound(w, r)
		return
	}

	if s.mics.Mic[idx].Active {
		sendProMessage(s.client, s.proCfg, s.mics.Mic[idx].MacroName)
	} else {
		ClearProMessage(s.client, s.proCfg)
	}

	s.mu.Lock()
	s.mics.Mic[idx].Active = !s.mics.Mic[idx].Active
	s.mu.Unlock()

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *micServer) setTapRate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if !s.beginMeasure() {
		http.Error(w, "a tap-rate measurement is already running", http.StatusConflict)
		return
	}

	device := strings.TrimSpace(r.FormValue("device"))
	if idx, err := strconv.Atoi(device); err == nil {
		devices, _ := clickrate.Devices()
		for _, dev := range devices {
			if dev.Index == idx {
				s.selectedDeviceIndex = dev.Index
				break
			}
		}
	}

	ctx, cancel := context.WithTimeout(r.Context(), tapRateDuration)
	defer cancel()

	result, err := clickrate.Measure(ctx, clickrate.Config{
		Device:    device,
		Duration:  tapRateDuration,
		Threshold: tapRateThreshold,
	})
	if err != nil {
		s.finishMeasure(nil, err.Error())
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	ms := int(math.Round(result.MedianMS))
	if ms <= 0 {
		s.finishMeasure(nil, "measured tap rate is zero; check the input level")
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	if err := s.sendTapRate(ms); err != nil {
		s.finishMeasure(nil, err.Error())
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	s.finishMeasure(&TapRateResult{
		MS:         ms,
		BPM:        60000 / float64(ms),
		Peaks:      result.Peaks,
		DeviceName: result.DeviceName,
	}, "")

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// sendTapRate sends the measured tempo to the Avantis. tempoMode selects the
// path: "mixing" (default) writes the delay time via MixingStation, "ahnet"
// sets the console's Global Tempo directly over AH-Net.
func (s *micServer) sendTapRate(ms int) error {
	if strings.EqualFold(s.tempoMode, "ahnet") {
		if s.avantisServer == "" {
			return fmt.Errorf("tempoMode=ahnet requires avantisServer in .env")
		}
		_, _, err := sendGlobalTempoBPM(s.avantisServer, 60000/float64(ms))
		return err
	}
	return sendMixingRate(s.client, s.mixingCfg, s.tapRateLocation(), ms)
}

// tapRateLocation prefers the location configured in .env.
func (s *micServer) tapRateLocation() string {
	if s.mixingCfg.Location != "" {
		return s.mixingCfg.Location
	}
	return tapRateLocation
}

// beginMeasure claims the single measurement slot, rejecting a second capture
// while one is already running.
func (s *micServer) beginMeasure() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.measuring {
		return false
	}
	s.measuring = true
	return true
}

// finishMeasure releases the measurement slot and records the outcome. A nil
// result keeps the previous tap rate on screen and shows errMsg instead.
func (s *micServer) finishMeasure(result *TapRateResult, errMsg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.measuring = false
	if result != nil {
		s.tapRate = result
		s.tapError = ""
		return
	}
	s.tapError = errMsg
}

func (s *micServer) handleMonitor(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var body struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "bad json"})
			return
		}
		s.countdownState.mutex.Lock()
		s.countdownState.enabled = body.Enabled
		if !body.Enabled {
			s.countdownState.inVideo = false
			s.countdownState.timerValue = ""
		}
		s.countdownState.mutex.Unlock()
	}
	w.Header().Set("Content-Type", "application/json")
	s.countdownState.mutex.Lock()
	out := map[string]interface{}{
		"enabled":          s.countdownState.enabled,
		"inCountdownVideo": s.countdownState.inVideo,
		"timerValue":       s.countdownState.timerValue,
	}
	s.countdownState.mutex.Unlock()
	json.NewEncoder(w).Encode(out)
}

func (s *micServer) setTempo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		json.NewEncoder(w).Encode(map[string]string{"error": "POST required"})
		return
	}

	bpm, err := tempoRequestBPM(r)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	if _, _, err := tempoPeriodForBPM(bpm); err != nil {
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	periodMs, actualBPM, err := sendGlobalTempoBPM(s.avantisServer, bpm)
	if err != nil {
		log.Printf("global tempo: %v", err)
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(w).Encode(map[string]interface{}{
		"status":   "ok",
		"bpm":      actualBPM,
		"periodMs": periodMs,
	})
}

// tempoRequestBPM accepts either ?bpm=120 or a JSON body {"bpm": 120}.
func tempoRequestBPM(r *http.Request) (float64, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("bpm"))
	if raw == "" {
		var body struct {
			BPM float64 `json:"bpm"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			return 0, fmt.Errorf("expected ?bpm=<number> or a JSON body {\"bpm\": <number>}")
		}
		return body.BPM, nil
	}
	bpm, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid bpm %q", raw)
	}
	return bpm, nil
}

func (s *micServer) transportPlay(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		json.NewEncoder(w).Encode(map[string]string{"error": "POST required"})
		return
	}

	if err := sendTransportPlay(s.avantisServer); err != nil {
		log.Printf("transport play: %v", err)
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}

	json.NewEncoder(w).Encode(map[string]string{"status": "ok", "transport": "play"})
}

// parseCountdownSeconds converts a countdown string such as "0:07:13" (H:MM:SS)
// or "1:11" (MM:SS) into a total number of seconds. It returns false when the
// string cannot be parsed.
func parseCountdownSeconds(value string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(value), ":")
	if len(parts) < 1 || len(parts) > 3 {
		return 0, false
	}

	total := 0
	multiplier := 1
	for i := len(parts) - 1; i >= 0; i-- {
		part := strings.TrimSpace(parts[i])
		num, err := strconv.Atoi(part)
		if err != nil || num < 0 {
			return 0, false
		}
		total += num * multiplier
		multiplier *= 60
	}
	return total, true
}

// evaluateCountdownTriggers checks whether the countdown has crossed the
// configured triggers (3:30 scene recall and 1:11 transport play) and fires
// them once per countdown session.
func (s *micServer) evaluateCountdownTriggers(state *CountdownState, seconds int) {
	state.mutex.Lock()
	defer state.mutex.Unlock()

	// A new countdown session starts whenever the timer jumps upward (the
	// countdown restarts from its initial value).
	newSession := state.lastSeconds < 0 || seconds > state.lastSeconds
	if newSession {
		state.playArmed = false
		state.playFired = false
		state.sceneArmed = false
		state.sceneFired = false
	}
	state.lastSeconds = seconds

	if !state.inVideo {
		return
	}

	// Arm a trigger once the countdown is observed above its threshold.
	if seconds > countdownSceneTriggerSeconds && !state.sceneArmed {
		state.sceneArmed = true
	}
	if seconds > countdownPlayTriggerSeconds && !state.playArmed {
		state.playArmed = true
	}

	if state.sceneArmed && !state.sceneFired && seconds <= countdownSceneTriggerSeconds {
		state.sceneFired = true
		go s.fireSceneRecall(state)
	}
	if state.playArmed && !state.playFired && seconds <= countdownPlayTriggerSeconds {
		state.playFired = true
		go s.fireTransportPlay(state)
	}
}

func (s *micServer) fireSceneRecall(state *CountdownState) {
	if s.avantisServer == "" {
		log.Printf("countdown scene: avantisServer is not configured")
		return
	}
	if s.countdownScene <= 0 {
		log.Printf("countdown scene: countdownScene is not configured")
		return
	}

	if err := sendSceneRecall(s.avantisServer, s.avantisMidiChannel, s.countdownSceneBank, s.countdownScene); err != nil {
		log.Printf("countdown scene: %v", err)
		return
	}
	log.Printf("countdown scene: recalled bank %d scene %d", s.countdownSceneBank, s.countdownScene)
}

func (s *micServer) fireTransportPlay(state *CountdownState) {
	if s.avantisServer == "" {
		log.Printf("countdown play: avantisServer is not configured")
		return
	}

	if err := sendTransportPlay(s.avantisServer); err != nil {
		log.Printf("countdown play: %v", err)
		return
	}
	log.Printf("countdown play: transport play sent")
}

func (s *micServer) firePostServiceScene() {
	if s.avantisServer == "" {
		log.Printf("post-service scene: avantisServer is not configured")
		return
	}
	if s.postServiceScene <= 0 {
		log.Printf("post-service scene: postServiceScene is not configured")
		return
	}

	if err := sendSceneRecall(s.avantisServer, s.avantisMidiChannel, s.countdownSceneBank, s.postServiceScene); err != nil {
		log.Printf("post-service scene: %v", err)
		return
	}
	log.Printf("post-service scene: recalled bank %d scene %d", s.countdownSceneBank, s.postServiceScene)
}

// presentationAction is what the monitor should do when a new presentation
// becomes current.
type presentationAction int

const (
	presentationIgnore presentationAction = iota
	presentationCountdown
	presentationPostService
	presentationServiceTempo
)

// knownServicePresentations are service-content presentations that should NOT
// trigger tempo detection. These names are expected to change weekly, so the
// tempo path must not rely on enumerating them; anything not in this list (and
// not one of the two special cases) is treated as unknown service content and
// does trigger tempo detection.
var knownServicePresentations = []string{
	"Pre-Service Slides",
	"Hosting Slides",
	"Epic News and Bumper",
	"Wrap Up Slides",
}

// knownServiceMessagePattern matches dated message slide decks such as
// "11-29-26 Message" (mm-dd-yy + " Message").
var knownServiceMessagePattern = regexp.MustCompile(`^\d{2}-\d{2}-\d{2}\s+Message$`)

// isKnownServicePresentation reports whether the presentation name is one of the
// known service-content decks that should NOT trigger tempo detection.
func isKnownServicePresentation(name string) bool {
	name = strings.TrimSpace(name)
	if name == "" {
		return false
	}
	for _, n := range knownServicePresentations {
		if strings.EqualFold(name, n) {
			return true
		}
	}
	return knownServiceMessagePattern.MatchString(name)
}

// classifyPresentation maps a ProPresenter presentation name to the action it
// should trigger.
//
//   - "Countdown Video" → countdown timer path (no tempo).
//   - "Post-Service Slides" → post-service scene recall (no tempo).
//   - Known service presentations (Pre-Service, Hosting, Epic News and Bumper,
//     Wrap Up, and dated "mm-dd-yy Message") → no tempo.
//   - Any other (unknown) presentation → tempo detection and setting.
func classifyPresentation(name string) presentationAction {
	name = strings.TrimSpace(name)
	if name == "" {
		return presentationIgnore
	}
	switch {
	case isVideoCountdownPresentation(name):
		return presentationCountdown
	case strings.EqualFold(name, postServicePresentation):
		return presentationPostService
	case isKnownServicePresentation(name):
		return presentationIgnore
	default:
		return presentationServiceTempo
	}
}

// evaluatePresentationChange reacts to a changed ProPresenter presentation
// name.
func (s *micServer) evaluatePresentationChange(state *CountdownState, name string) {
	switch classifyPresentation(name) {
	case presentationCountdown:
		// The countdown video is driven by the timer path, nothing extra to do.
	case presentationPostService:
		go s.firePostServiceScene()
	case presentationServiceTempo:
		go s.triggerServiceTempo()
	}
}

// triggerServiceTempo triggers the tempo detection and setting flow for the
// current service presentation.
func (s *micServer) triggerServiceTempo() {
	if s.tempoMode == "" {
		return
	}
	// The tempo that gets sent comes from the most recent tap-rate detection;
	// when no measurement exists we fall back to a fixed default period.
	ms := 3000
	if s.tapRate != nil && s.tapRate.MS > 0 {
		ms = s.tapRate.MS
	}
	if err := s.sendTapRate(int(ms)); err != nil {
		log.Printf("service tempo: %v", err)
	}
}

func (s *micServer) monitorLoop(client *http.Client, state *CountdownState) {
	for {
		state.mutex.Lock()
		enabled := state.enabled
		state.mutex.Unlock()

		if !enabled {
			time.Sleep(1 * time.Second)
			continue
		}

		reqBody := []byte(`["timer/video_countdown","presentation/current"]`)
		req, err := http.NewRequest(http.MethodPost, state.url, bytes.NewReader(reqBody))
		if err != nil {
			time.Sleep(1 * time.Second)
			continue
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			log.Printf("monitor: %v", err)
			time.Sleep(1 * time.Second)
			continue
		}

		// Stream the response body line-by-line so we don't wait for EOF.
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var obj map[string]interface{}
			if err := json.Unmarshal([]byte(line), &obj); err != nil {
				continue
			}
			urlVal, ok := obj["url"].(string)
			if !ok {
				continue
			}

			if urlVal == "presentation/current" {
				if m, ok := obj["data"].(map[string]interface{}); ok {
					pres, ok := m["presentation"].(map[string]interface{})
					if !ok {
						continue
					}
					idMap, ok := pres["id"].(map[string]interface{})
					if !ok {
						continue
					}
					name, ok := idMap["name"].(string)
					if !ok {
						continue
					}
					state.mutex.Lock()
					state.inVideo = isVideoCountdownPresentation(strings.TrimSpace(name))
					changed := state.lastPresentationName != name
					state.lastPresentationName = name
					state.mutex.Unlock()

					if changed {
						s.evaluatePresentationChange(state, name)
					}
				}
			} else if urlVal == "timer/video_countdown" {
				if timerVal, ok := obj["data"].(string); ok && timerVal != "" {
					state.mutex.Lock()
					inVideo := state.inVideo
					if inVideo {
						state.timerValue = timerVal
					}
					state.mutex.Unlock()

					if inVideo {
						if seconds, ok := parseCountdownSeconds(timerVal); ok {
							s.evaluateCountdownTriggers(state, seconds)
						}
					}
				}
			}
		}
		time.Sleep(1 * time.Second)
	}
}

func startServer(client *http.Client, mics Mics, proCfg, mixingCfg APIConfig, defaultSoundSource string, countdownState *CountdownState, avantisServer string, tempoMode string, avantisMidiChannel int, countdownScene int, countdownSceneBank int, postServiceScene int) {
	srv := newMicServer(client, mics, proCfg, mixingCfg, defaultSoundSource, countdownState, avantisServer, tempoMode, avantisMidiChannel, countdownScene, countdownSceneBank, postServiceScene)

	mux := http.NewServeMux()
	mux.HandleFunc("/", srv.index)
	mux.HandleFunc("/toggle/", srv.toggle)
	mux.HandleFunc("/setTapRate", srv.setTapRate)
	mux.HandleFunc("/monitor", srv.handleMonitor)
	mux.HandleFunc("/transport/play", srv.transportPlay)
	mux.HandleFunc("/tempo", srv.setTempo)

	go srv.monitorLoop(client, countdownState)

	addr := ":" + strconv.Itoa(serverPort)
	log.Printf("listening on http://localhost:%d", serverPort)
	log.Fatal(http.ListenAndServe(addr, mux))
}
