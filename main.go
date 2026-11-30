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
	mutex                sync.Mutex
	enabled              bool
	inVideo              bool
	timerValue           string
	url                  string
	lastPresentationName string
	playArmed            bool
	playFired            bool
	sceneArmed           bool
	sceneFired           bool
	lastSeconds          int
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
	countdownState := &CountdownState{url: monitorURL, lastPresentationName: ""}

	avantisServer := environment["avantisServer"]
	tempoMode := environment["tempoMode"]

	avantisMidiChannel := 12
	if ch, err := strconv.Atoi(environment["avantisMidiChannel"]); err == nil && ch >= 1 && ch <= 16 {
		avantisMidiChannel = ch - 1
	}

	countdownScene := 0
	if scene, err := strconv.Atoi(environment["countdownScene"]); err == nil && scene >= 1 && scene <= 128 {
		countdownScene = scene
	}

	countdownSceneBank := 1
	if bank, err := strconv.Atoi(environment["countdownSceneBank"]); err == nil && bank >= 1 && bank <= 128 {
		countdownSceneBank = bank
	}

	postServiceScene := 0
	if scene, err := strconv.Atoi(environment["postServiceScene"]); err == nil && scene >= 1 && scene <= 128 {
		postServiceScene = scene
	}

	startServer(client, mics, proCfg, mixingCfg, defaultSoundSource, countdownState, avantisServer, tempoMode, avantisMidiChannel, countdownScene, countdownSceneBank, postServiceScene)
}
