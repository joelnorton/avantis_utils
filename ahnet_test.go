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
