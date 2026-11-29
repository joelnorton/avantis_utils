package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
)

// Sends a stage message to ProPresenter
func sendProMessage(client *http.Client, cfg APIConfig, macroName string) {

	url := fmt.Sprintf("http://%s:%d/v1/stage/message", cfg.Server, cfg.Port)
	message := fmt.Sprintf("CHECK %s", macroName)
	payload, err := json.Marshal(message)
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPut, url, bytes.NewBuffer(payload))
	if err != nil {
		return
	}
	req.Header.Set("accept", "*/*")
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
}

// Clears the stage message on ProPresenter
func ClearProMessage(client *http.Client, cfg APIConfig) {

	url := fmt.Sprintf("http://%s:%d/v1/stage/message", cfg.Server, cfg.Port)
	req, err := http.NewRequest(http.MethodDelete, url, nil)
	if err != nil {
		return
	}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
}

func sendMixingRate(client *http.Client, cfg APIConfig, location string, value int) error {

	//http://localhost:8080/console/data/set/fx.rack.0.tl/val
	url := fmt.Sprintf("http://%s:%d/console/data/set/%s/val", cfg.Server, cfg.Port, location)
	// {"fade": 0, "value": 800.0}
	jsonData := []byte(`{"fade": 0, "value": ` + strconv.Itoa(value) + `}`)
	resp, err := client.Post(url, "application/json", bytes.NewBuffer(jsonData))
	if err != nil {
		return fmt.Errorf("posting mixing rate: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("mixing server returned %s", resp.Status)
	}
	return nil
}
