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

// sendSceneRecall recalls a scene via MIDI TCP/IP. The protocol first selects
// a bank with Bank Select (Control Change 0) and then selects the scene within
// that bank with Program Change. Scene numbers are 1-based within the bank.
func sendSceneRecall(server string, midiChannel int, bank int, scene int) error {
	if server == "" {
		return fmt.Errorf("avantis server address is not configured")
	}
	if midiChannel < 0 || midiChannel > 15 {
		return fmt.Errorf("invalid midi channel %d", midiChannel)
	}
	if scene < 1 || scene > 128 {
		return fmt.Errorf("invalid scene %d", scene)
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

	// Bank Select: control change 0 (Bank MSB) with the bank value (1-based
	// in this protocol, so bank 1 -> 0x00).
	if err := writeMidiCC(conn, midiChannel, 0, byte(bank-1)); err != nil {
		return err
	}

	// Program Change selects the scene within the selected bank (1-based).
	if err := writeMidiPC(conn, midiChannel, byte(scene-1)); err != nil {
		return err
	}

	return nil
}

func writeMidiCC(conn net.Conn, channel int, controller byte, value byte) error {
	msg := []byte{0xB0 + byte(channel), controller, value}
	if err := writeMidiMsg(conn, msg); err != nil {
		return err
	}
	return nil
}

func writeMidiPC(conn net.Conn, channel int, value byte) error {
	msg := []byte{0xC0 + byte(channel), value}
	if err := writeMidiMsg(conn, msg); err != nil {
		return err
	}
	return nil
}

func writeMidiMsg(conn net.Conn, msg []byte) error {
	if err := conn.SetWriteDeadline(time.Now().Add(midiTimeout)); err != nil {
		return fmt.Errorf("setting write deadline: %w", err)
	}
	if _, err := conn.Write(msg); err != nil {
		return fmt.Errorf("sending midi message: %w", err)
	}
	return nil
}
