package main

import (
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joho/godotenv"
)

const DefaultMicColors = "Red Blue Purple Yellow Green Pastor1 Pastor2 Orange"

type CountdownState struct {
	mutex      sync.Mutex
	enabled    bool
	inVideo    bool
	timerValue string
	url        string
}

func main() {

	environment, err := godotenv.Read(".env")
	if err != nil {
		log.Fatal(err)
	}

	proPort, err := strconv.Atoi(environment["proPort"])
	mixingPort, err := strconv.Atoi(environment["mixingPort"])
	proCfg := APIConfig{Server: environment["proServer"], Port: proPort}
	mixingCfg := APIConfig{Server: environment["mixingServer"], Port: mixingPort, Location: environment["mixingLocation"]}

	client := &http.Client{
		Timeout: 15 * time.Second,
	}

	micColors := environment["micColors"]
	if micColors == "" {
		micColors = DefaultMicColors
	}
	micsList := strings.Split(micColors, " ")

	mics := Mics{Mic: make([]MicStatus, len(micsList))}
	for i := range mics.Mic {
		macroName := micsList[i]
		mics.Mic[i] = MicStatus{Name: micsList[i], Active: true, MacroName: macroName}
	}

	defaultSoundSource := environment["default_sound_source"]

	monitorURL := fmt.Sprintf("http://%s:%d/v1/status/updates", proCfg.Server, proCfg.Port)
	countdownState := &CountdownState{url: monitorURL}

	avantisServer := environment["avantisServer"]
	tempoMode := environment["tempoMode"]

	startServer(client, mics, proCfg, mixingCfg, defaultSoundSource, countdownState, avantisServer, tempoMode)
}
