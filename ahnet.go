package main

import (
	"crypto/rand"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"time"
)

// The Avantis exposes two separate TCP services:
//
//	51325 - documented MIDI/TCP protocol (notes, NRPN, MMC, SysEx)
//	51321 - AH-Net, the internal control protocol used by Director/MixPad
//
// Global Tempo is only available on AH-Net, so it needs its own session.
const ahNetPort = 51321

// Global Tempo limits used by the Avantis (and the Companion module).
const (
	GlobalTempoMinBPM = 20
	GlobalTempoMaxBPM = 300
)

// ahNetTimeout bounds the dial, the session handshake and each write.
const ahNetTimeout = 2 * time.Second

// ahNetSession is an initialized AH-Net control session.
type ahNetSession struct {
	conn net.Conn
}

// ahNetSessionInitMessage builds the session initialization frame Director
// sends first: E0 00 04 01 03 <token hi> <token lo> E7.
func ahNetSessionInitMessage(token [2]byte) []byte {
	return []byte{0xE0, 0x00, 0x04, 0x01, 0x03, token[0], token[1], 0xE7}
}

// isAhNetSessionAck reports whether frame is the console's session
// acknowledgement: E0 00 04 02 03 xx xx E7.
func isAhNetSessionAck(frame []byte) bool {
	return len(frame) == 8 &&
		frame[0] == 0xE0 &&
		frame[1] == 0x00 &&
		frame[2] == 0x04 &&
		frame[3] == 0x02 &&
		frame[4] == 0x03 &&
		frame[7] == 0xE7
}

// dialAhNetAddr opens an AH-Net session against an explicit host:port.
func dialAhNetAddr(addr string, timeout time.Duration) (*ahNetSession, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, fmt.Errorf("connecting to avantis AH-Net at %s: %w", addr, err)
	}

	var token [2]byte
	if _, err := rand.Read(token[:]); err != nil {
		conn.Close()
		return nil, fmt.Errorf("generating AH-Net client token: %w", err)
	}

	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		conn.Close()
		return nil, fmt.Errorf("setting AH-Net deadline: %w", err)
	}
	if _, err := conn.Write(ahNetSessionInitMessage(token)); err != nil {
		conn.Close()
		return nil, fmt.Errorf("initializing AH-Net session: %w", err)
	}
	if err := readAhNetSessionAck(conn); err != nil {
		conn.Close()
		return nil, err
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		conn.Close()
		return nil, fmt.Errorf("clearing AH-Net deadline: %w", err)
	}

	return &ahNetSession{conn: conn}, nil
}

// dialAhNet opens an AH-Net session to the console on the standard port.
func dialAhNet(server string, timeout time.Duration) (*ahNetSession, error) {
	if server == "" {
		return nil, fmt.Errorf("avantis server address is not configured")
	}
	return dialAhNetAddr(net.JoinHostPort(server, strconv.Itoa(ahNetPort)), timeout)
}

// readAhNetSessionAck waits for the console's session acknowledgement. The
// console may emit other frames first, so the stream is scanned for the 0xE0
// start byte before the eight byte frame is validated.
func readAhNetSessionAck(conn net.Conn) error {
	frame := make([]byte, 8)
	if _, err := io.ReadFull(conn, frame[:1]); err != nil {
		return fmt.Errorf("reading AH-Net session acknowledgement: %w", err)
	}
	for frame[0] != 0xE0 {
		if _, err := io.ReadFull(conn, frame[:1]); err != nil {
			return fmt.Errorf("reading AH-Net session acknowledgement: %w", err)
		}
	}
	if _, err := io.ReadFull(conn, frame[1:]); err != nil {
		return fmt.Errorf("reading AH-Net session acknowledgement: %w", err)
	}
	if !isAhNetSessionAck(frame) {
		return fmt.Errorf("unexpected AH-Net session acknowledgement % x", frame)
	}
	return nil
}

// Close ends the session, flushing anything the console still wants to send
// before the socket is torn down.
func (s *ahNetSession) Close() error {
	if tcp, ok := s.conn.(*net.TCPConn); ok {
		_ = tcp.CloseWrite()
		_ = tcp.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
		_, _ = io.Copy(io.Discard, tcp)
	}
	return s.conn.Close()
}

// globalTempoPeriodMessage builds the AH-Net Global Tempo write:
//
//	F0 00 01 00 38 0F 0D 10 00 00 02 <period hi> <period lo> F7
//
// periodMs is the number of milliseconds per beat (60000 / BPM).
func globalTempoPeriodMessage(periodMs int) []byte {
	return []byte{
		0xF0,
		0x00,
		0x01,
		0x00,
		0x38,
		0x0F,
		0x0D,
		0x10,
		0x00,
		0x00,
		0x02,
		byte((periodMs >> 8) & 0xFF),
		byte(periodMs & 0xFF),
		0xF7,
	}
}

// tempoPeriodForBPM converts a BPM value to the whole-millisecond period the
// console accepts, returning the BPM that period actually represents.
func tempoPeriodForBPM(bpm float64) (int, float64, error) {
	if math.IsNaN(bpm) || math.IsInf(bpm, 0) || bpm < GlobalTempoMinBPM || bpm > GlobalTempoMaxBPM {
		return 0, 0, fmt.Errorf("global tempo must be %d-%d BPM", GlobalTempoMinBPM, GlobalTempoMaxBPM)
	}
	periodMs := int(math.Round(60000 / bpm))
	if periodMs < 1 {
		return 0, 0, fmt.Errorf("global tempo %g BPM is out of range", bpm)
	}
	return periodMs, 60000 / float64(periodMs), nil
}

// SendGlobalTempoPeriod writes a tempo period to the open AH-Net session.
func (s *ahNetSession) SendGlobalTempoPeriod(periodMs int) error {
	if periodMs < 200 || periodMs > 3000 {
		return fmt.Errorf("global tempo period must be 200-3000 ms, got %d", periodMs)
	}
	if err := s.conn.SetWriteDeadline(time.Now().Add(ahNetTimeout)); err != nil {
		return fmt.Errorf("setting AH-Net write deadline: %w", err)
	}
	if _, err := s.conn.Write(globalTempoPeriodMessage(periodMs)); err != nil {
		return fmt.Errorf("sending global tempo to avantis: %w", err)
	}
	return nil
}

// sendGlobalTempoBPM sets the Avantis Global Tempo directly over AH-Net. It
// returns the period actually sent and the BPM that period represents.
func sendGlobalTempoBPM(server string, bpm float64) (int, float64, error) {
	periodMs, actualBPM, err := tempoPeriodForBPM(bpm)
	if err != nil {
		return 0, 0, err
	}

	session, err := dialAhNet(server, ahNetTimeout)
	if err != nil {
		return 0, 0, err
	}
	defer session.Close()

	if err := session.SendGlobalTempoPeriod(periodMs); err != nil {
		return 0, 0, err
	}
	return periodMs, actualBPM, nil
}

// sendTapRateViaAhnet converts a delay period in milliseconds into a global
// tempo in BPM and writes it directly to the Avantis over AH-Net. It returns the
// period actually sent and the BPM that period represents.
func sendTapRateViaAhnet(server string, periodMs int) (int, float64, error) {
	return sendGlobalTempoBPM(server, 60000/float64(periodMs))
}
