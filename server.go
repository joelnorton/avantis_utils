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
)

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

	selectedDeviceIndex int
	defaultSoundSource  string
	countdownState      *CountdownState
	avantisServer       string
	tempoMode           string
}

func newMicServer(client *http.Client, mics Mics, proCfg, mixingCfg APIConfig, defaultSoundSource string, countdownState *CountdownState, avantisServer, tempoMode string) *micServer {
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
	}
}

func (s *micServer) index(w http.ResponseWriter, r *http.Request) {
	devices, deviceErr := clickrate.Devices()

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.selectedDeviceIndex == -1 && s.defaultSoundSource != "" {
		for i, dev := range devices {
			if strings.Contains(strings.ToLower(dev.Name), strings.ToLower(s.defaultSoundSource)) {
				s.selectedDeviceIndex = i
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
		for i, dev := range devices {
			if dev.Index == idx {
				s.selectedDeviceIndex = i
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
					if name == "Countdown Video" {
						state.inVideo = true
					} else {
						state.inVideo = false
					}
					state.mutex.Unlock()
				}
			} else if urlVal == "timer/video_countdown" {
				if timerVal, ok := obj["data"].(string); ok && timerVal != "" {
					state.mutex.Lock()
					if state.inVideo {
						state.timerValue = timerVal
					}
					state.mutex.Unlock()
				}
			}
		}
		time.Sleep(1 * time.Second)
	}
}

func startServer(client *http.Client, mics Mics, proCfg, mixingCfg APIConfig, defaultSoundSource string, countdownState *CountdownState, avantisServer, tempoMode string) {
	srv := newMicServer(client, mics, proCfg, mixingCfg, defaultSoundSource, countdownState, avantisServer, tempoMode)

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
