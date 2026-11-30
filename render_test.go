package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestIndexTemplateRenders(t *testing.T) {
	data := pageData{
		Mics: Mics{Mic: []MicStatus{
			{Name: "Red", Active: true, MacroName: "Red_On"},
			{Name: "Blue", Active: false, MacroName: "Blue_On"},
		}},
		SelectedDeviceIndex: -1,
		Countdown:           CountdownView{Enabled: true, InVideo: true, TimerValue: "0:03:30"},
	}

	var buf bytes.Buffer
	if err := indexTemplate.Execute(&buf, data); err != nil {
		t.Fatalf("index template execute: %v", err)
	}

	out := buf.String()
	for _, want := range []string{"Red", "Blue", "Video Countdown", "Mics"} {
		if !strings.Contains(out, want) {
			t.Fatalf("rendered page missing %q", want)
		}
	}
}
