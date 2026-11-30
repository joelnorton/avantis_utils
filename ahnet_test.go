package main

import (
	"bytes"
	"encoding/hex"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestGlobalTempoPeriodMessage(t *testing.T) {
	tests := []struct {
		name     string
		periodMs int
		wantHex  string
	}{
		{name: "120 BPM", periodMs: 500, wantHex: "f0000100380f0d1000000201f4f7"},
		{name: "captured 46.3 BPM", periodMs: 1295, wantHex: "f0000100380f0d10000002050ff7"},
		{name: "20 BPM upper period bound", periodMs: 3000, wantHex: "f0000100380f0d100000020bb8f7"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := hex.EncodeToString(globalTempoPeriodMessage(tc.periodMs))
			if got != tc.wantHex {
				t.Fatalf("globalTempoPeriodMessage(%d) = %s, want %s", tc.periodMs, got, tc.wantHex)
			}
		})
	}
}

func TestTempoPeriodForBPM(t *testing.T) {
	periodMs, actualBPM, err := tempoPeriodForBPM(120)
	if err != nil {
		t.Fatalf("tempoPeriodForBPM(120): %v", err)
	}
	if periodMs != 500 {
		t.Fatalf("period = %d, want 500", periodMs)
	}
	if actualBPM != 120 {
		t.Fatalf("actual BPM = %g, want 120", actualBPM)
	}

	periodMs, actualBPM, err = tempoPeriodForBPM(46.3)
	if err != nil {
		t.Fatalf("tempoPeriodForBPM(46.3): %v", err)
	}
	if periodMs != 1296 {
		t.Fatalf("period = %d, want 1296", periodMs)
	}
	if got := actualBPM; got < 46.29 || got > 46.30 {
		t.Fatalf("actual BPM = %g, want ~46.3", got)
	}

	for _, bpm := range []float64{0, 19, 19.99, 300.01, 301} {
		if _, _, err := tempoPeriodForBPM(bpm); err == nil {
			t.Fatalf("tempoPeriodForBPM(%g) accepted an out-of-range tempo", bpm)
		}
	}
}

func TestAhNetSessionHandshakeAndTempoWrite(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	type captured struct {
		init  []byte
		tempo []byte
		err   error
	}
	done := make(chan captured, 1)

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			done <- captured{err: err}
			return
		}
		defer conn.Close()

		init := make([]byte, 8)
		if _, err := io.ReadFull(conn, init); err != nil {
			done <- captured{err: err}
			return
		}

		// Captured console acknowledgement.
		if _, err := conn.Write([]byte{0xE0, 0x00, 0x04, 0x02, 0x03, 0xC8, 0x7D, 0xE7}); err != nil {
			done <- captured{err: err}
			return
		}

		tempo := make([]byte, 14)
		if _, err := io.ReadFull(conn, tempo); err != nil {
			done <- captured{err: err}
			return
		}
		done <- captured{init: init, tempo: tempo}
	}()

	session, err := dialAhNetAddr(ln.Addr().String(), 2*time.Second)
	if err != nil {
		t.Fatalf("dialAhNetAddr: %v", err)
	}
	if err := session.SendGlobalTempoPeriod(500); err != nil {
		t.Fatalf("SendGlobalTempoPeriod: %v", err)
	}
	if err := session.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	got := <-done
	if got.err != nil {
		t.Fatalf("fake console: %v", got.err)
	}

	if !bytes.Equal(got.init[:5], []byte{0xE0, 0x00, 0x04, 0x01, 0x03}) || got.init[7] != 0xE7 {
		t.Fatalf("session init frame = % x, want e0 00 04 01 03 xx xx e7", got.init)
	}

	wantTempo, err := hex.DecodeString("f0000100380f0d1000000201f4f7")
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !bytes.Equal(got.tempo, wantTempo) {
		t.Fatalf("tempo frame = % x, want % x", got.tempo, wantTempo)
	}
}

func TestAhNetSessionRejectsUnexpectedAck(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 8)
		if _, err := io.ReadFull(conn, buf); err != nil {
			return
		}
		// Echo the init frame back instead of acknowledging it.
		_, _ = conn.Write(buf)
	}()

	if _, err := dialAhNetAddr(ln.Addr().String(), 2*time.Second); err == nil {
		t.Fatal("dialAhNetAddr accepted a non-acknowledgement frame")
	}
}

func TestDialAhNetRequiresServer(t *testing.T) {
	if _, err := dialAhNet("", time.Second); err == nil {
		t.Fatal("dialAhNet accepted an empty server address")
	}
}

func TestSendTapRateSelectsMode(t *testing.T) {
	// ahnet path: nothing listening on 51321, so expect the AH-Net dial error.
	s := &micServer{tempoMode: "ahnet", avantisServer: "127.0.0.1"}
	err := s.sendTapRate(500)
	if err == nil || !strings.Contains(err.Error(), "AH-Net") {
		t.Fatalf("ahnet mode: err = %v, want an AH-Net error", err)
	}

	// mixing path: nothing listening on the MixingStation port, so expect the
	// HTTP error instead of an AH-Net one.
	s = &micServer{tempoMode: "mixing", client: &http.Client{}, mixingCfg: APIConfig{Server: "127.0.0.1", Port: 59999}}
	err = s.sendTapRate(500)
	if err == nil || strings.Contains(err.Error(), "AH-Net") {
		t.Fatalf("mixing mode: err = %v, want a MixingStation error", err)
	}

	// an unknown mode falls back to the MixingStation path
	s = &micServer{tempoMode: "bogus", client: &http.Client{}, mixingCfg: APIConfig{Server: "127.0.0.1", Port: 59999}}
	if err := s.sendTapRate(500); err == nil || strings.Contains(err.Error(), "AH-Net") {
		t.Fatalf("unknown mode: err = %v, want a MixingStation error", err)
	}

	// ahnet without a configured server fails fast
	s = &micServer{tempoMode: "ahnet"}
	if err := s.sendTapRate(500); err == nil {
		t.Fatal("ahnet mode without avantisServer should fail")
	}
}

func TestParseCountdownSeconds(t *testing.T) {
	tests := []struct {
		in   string
		want int
		ok   bool
	}{
		{"0:07:13", 433, true},
		{"0:03:30", 210, true},
		{"0:01:11", 71, true},
		{"3:30", 210, true},
		{"1:11", 71, true},
		{"71", 71, true}, // 71 seconds as just seconds
		{"invalid", 0, false},
		{"1:2:3:4", 0, false},
		{"a:b", 0, false},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			got, ok := parseCountdownSeconds(tc.in)
			if ok != tc.ok || got != tc.want {
				t.Fatalf("parseCountdownSeconds(%q) = (%d, %v), want (%d, %v)", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestCountdownTriggerArming(t *testing.T) {
	// Simulate a countdown from 5:00 down to 0, verifying arming/firing behavior.
	// We use a fresh state for each check.
	state := &CountdownState{
		inVideo:     true,
		lastSeconds: -1,
	}

	// countdown from 300 to 0, step by step
	prevFiredScene := false
	prevFiredPlay := false
	for sec := 300; sec >= 0; sec -= 10 {
		s := &micServer{}
		s.evaluateCountdownTriggers(state, sec)

		// Check arming: scene arms above 210, play arms above 71
		if sec > 210 && !state.sceneArmed {
			t.Fatalf("sec=%d: scene should be armed", sec)
		}
		if sec > 71 && !state.playArmed {
			t.Fatalf("sec=%d: play should be armed", sec)
		}

		// Scene fires when armed and drops to <= 210
		if sec <= 210 && sec > 71 {
			if !state.sceneFired {
				t.Fatalf("sec=%d: scene should have fired", sec)
			}
			if state.playFired {
				t.Fatalf("sec=%d: play should NOT have fired yet", sec)
			}
			if state.sceneFired != prevFiredScene {
				// Only fire once
				prevFiredScene = state.sceneFired
			}
		}

		// Play fires when armed and drops to <= 71
		if sec <= 71 {
			if !state.playFired {
				t.Fatalf("sec=%d: play should have fired", sec)
			}
			if state.playFired != prevFiredPlay {
				prevFiredPlay = state.playFired
			}
		}
	}

	// Restart: countdown goes back up, should re-arm
	state.lastSeconds = -1 // simulate new session
	s2 := &micServer{}
	s2.evaluateCountdownTriggers(state, 300)
	if state.sceneFired || state.playFired {
		t.Fatal("after restart, triggers should be reset")
	}
	if !state.sceneArmed || !state.playArmed {
		t.Fatal("after restart, triggers should be re-armed")
	}
}

func TestCountdownTriggerOnlyInVideo(t *testing.T) {
	state := &CountdownState{inVideo: false, lastSeconds: -1}
	s := &micServer{}
	s.evaluateCountdownTriggers(state, 100)
	if state.sceneArmed || state.playArmed {
		t.Fatal("triggers should not arm when inVideo=false")
	}

	state.inVideo = true
	s.evaluateCountdownTriggers(state, 100)
	// 100s > play threshold (71s) but < scene threshold (210s)
	if !state.playArmed {
		t.Fatal("play trigger should arm when inVideo=true and above threshold")
	}
	if state.sceneArmed {
		t.Fatal("scene trigger should NOT arm below its own threshold")
	}
	if state.playFired || state.sceneFired {
		t.Fatal("nothing should fire yet")
	}

	// Drop below the play threshold: play fires once.
	s.evaluateCountdownTriggers(state, 70)
	if !state.playFired {
		t.Fatal("play trigger should fire when crossing below threshold")
	}

	// Restart: countdown goes back up, should re-arm
	state.lastSeconds = -1
	s.evaluateCountdownTriggers(state, 300)
	if state.sceneFired || state.playFired {
		t.Fatal("after restart, triggers should be reset")
	}
	if !state.sceneArmed || !state.playArmed {
		t.Fatal("after restart, triggers should be re-armed")
	}
}

func TestIsServiceTempoPresentation(t *testing.T) {
	tests := []struct {
		name    string
		present string
		want    bool
	}{
		{"countdown video", "Countdown Video", false},
		{"post-service slides", "Post-Service Slides", false},
		{"pre-service slides", "Pre-Service Slides", true},
		{"hosting slides", "Hosting Slides", true},
		{"epic news and bumper", "Epic News and Bumper", true},
		{"wrap up slides", "Wrap Up Slides", true},
		{"dated message", "11-29-26 Message", true},
		{"other presentation", "Announcements", false},
		{"", "", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := isServiceTempoPresentation(tc.present)
			if got != tc.want {
				t.Fatalf("isServiceTempoPresentation(%q) = %v, want %v", tc.present, got, tc.want)
			}
		})
	}
}

func TestCountdownPresentationChange(t *testing.T) {
	tests := []struct {
		name    string
		present string
		want    presentationAction
	}{
		{"countdown video", "Countdown Video", presentationCountdown},
		{"post-service slides", "Post-Service Slides", presentationPostService},
		{"pre-service slides", "Pre-Service Slides", presentationServiceTempo},
		{"hosting slides", "Hosting Slides", presentationServiceTempo},
		{"epic news and bumper", "Epic News and Bumper", presentationServiceTempo},
		{"wrap up slides", "Wrap Up Slides", presentationServiceTempo},
		{"dated message", "11-29-26 Message", presentationServiceTempo},
		{"other presentation", "Announcements", presentationIgnore},
		{"empty", "", presentationIgnore},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyPresentation(tc.present)
			if got != tc.want {
				t.Fatalf("classifyPresentation(%q) = %v, want %v", tc.present, got, tc.want)
			}
		})
	}
}

func TestEvalPresentationChangeRoutesPostService(t *testing.T) {
	// The MIDI dialers use the fixed AvantisMIDIPort, so the fake console must
	// listen there. Skip if the port is already taken (e.g. a real console).
	ln, err := net.Listen("tcp", "127.0.0.1:51325")
	if err != nil {
		t.Skipf("port 51325 unavailable: %v", err)
	}
	defer ln.Close()

	done := make(chan []byte, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			done <- nil
			return
		}
		defer conn.Close()
		all, err := io.ReadAll(conn)
		if err != nil && err != io.EOF {
			done <- nil
			return
		}
		done <- all
	}()

	s := &micServer{
		avantisServer:      "127.0.0.1",
		avantisMidiChannel: 11, // channel 12 → 0x0B (status 0xBB)
		countdownScene:     0,
		countdownSceneBank: 1,
		postServiceScene:   5,
	}
	state := &CountdownState{}
	s.evaluatePresentationChange(state, "Post-Service Slides")

	select {
	case got := <-done:
		if got == nil {
			t.Fatal("firePostServiceScene did not connect to the fake console")
		}
		// Expect Bank Select CC 0 bank 0x00 on channel 12 (status 0xBB),
		// then Program Change scene 4 (0x04 → status 0xCD).
		// Expect Bank Select CC 0 bank 0x00 on channel 12 (0xBB),
		// then Program Change scene 5-1 = 0x04 (0xC0+11 = 0xCB).
		want := []byte{0xBB, 0x00, 0x00, 0xCB, 0x04}
		if !bytes.Equal(got, want) {
			t.Fatalf("post-service bytes = % x, want % x", got, want)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for post-service scene recall")
	}
}
