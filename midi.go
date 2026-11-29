package main

import (
	"fmt"
	"net"
	"strconv"
	"time"
)

// AvantisMIDIPort is the fixed TCP port the Avantis listens on for MIDI
// (Avantis MIDI TCP/IP Protocol, firmware V2.0 and later).
const AvantisMIDIPort = 51325

// MIDI Machine Control (MMC) transport control values.
const (
	MMCStop        byte = 0x01
	MMCPlay        byte = 0x02
	MMCFastForward byte = 0x04
	MMCRewind      byte = 0x05
	MMCRecord      byte = 0x06
	MMCPause       byte = 0x09
)

// midiTimeout bounds how long we wait to connect to or write to the Avantis.
const midiTimeout = 2 * time.Second

// sendTransportControl sends a MIDI Machine Control (MMC) transport command to
// the Avantis over its MIDI TCP/IP port.
//
// The message is the MMC SysEx string documented for Transport Control:
//
//	F0, 7F, 7F, 06, TC, F7
func sendTransportControl(server string, control byte) error {
	if server == "" {
		return fmt.Errorf("avantis server address is not configured")
	}

	addr := net.JoinHostPort(server, strconv.Itoa(AvantisMIDIPort))
	conn, err := net.DialTimeout("tcp", addr, midiTimeout)
	if err != nil {
		return fmt.Errorf("connecting to avantis at %s: %w", addr, err)
	}
	defer conn.Close()

	if err := conn.SetWriteDeadline(time.Now().Add(midiTimeout)); err != nil {
		return fmt.Errorf("setting write deadline: %w", err)
	}

	msg := []byte{0xF0, 0x7F, 0x7F, 0x06, control, 0xF7}
	if _, err := conn.Write(msg); err != nil {
		return fmt.Errorf("sending transport control to avantis: %w", err)
	}

	return nil
}

// sendTransportPlay tells the Avantis to start playback (MMC Play).
func sendTransportPlay(server string) error {
	return sendTransportControl(server, MMCPlay)
}
