package cdg

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	PacketSize = 24
	CommandCDG = 0x09
)

// Packet is one CD+G subcode packet. Non-CDG packets are preserved because
// every packet occupies 1/300 second of the graphics timeline.
type Packet struct {
	Command     byte
	Instruction byte
	Data        [16]byte
}

func (p Packet) IsCDG() bool { return p.Command&0x3f == CommandCDG }

func (p Packet) IsCDGCommand() bool {
	if !p.IsCDG() {
		return false
	}
	switch p.Instruction & 0x3f {
	case 1, 2, 6, 20, 24, 28, 30, 31, 38:
		return true
	default:
		return false
	}
}

type DiagnosticKind string

const (
	DiagnosticTrailingBytes DiagnosticKind = "trailing_bytes"
)

type ParseDiagnostic struct {
	Kind          DiagnosticKind
	TrailingBytes int
}

// ZipError distinguishes container/entry failures from plain CDG read
// failures so the service can expose the frozen zip_failed error code.
type ZipError struct{ Err error }

func (e ZipError) Error() string { return e.Err.Error() }
func (e ZipError) Unwrap() error { return e.Err }

type ParseResult struct {
	Packets    []Packet
	Diagnostic *ParseDiagnostic
}

func (r ParseResult) HasCDGCommands() bool {
	for _, packet := range r.Packets {
		if packet.IsCDGCommand() {
			return true
		}
	}
	return false
}

func ParseBytes(bytes []byte) []Packet {
	return ParseBytesWithDiagnostics(bytes).Packets
}

func ParseBytesWithDiagnostics(raw []byte) ParseResult {
	count := len(raw) / PacketSize
	packets := make([]Packet, 0, count)
	for i := 0; i < count; i++ {
		offset := i * PacketSize
		var data [16]byte
		copy(data[:], raw[offset+4:offset+20])
		packets = append(packets, Packet{
			Command:     raw[offset],
			Instruction: raw[offset+1],
			Data:        data,
		})
	}
	var diagnostic *ParseDiagnostic
	if trailing := len(raw) % PacketSize; trailing != 0 {
		diagnostic = &ParseDiagnostic{Kind: DiagnosticTrailingBytes, TrailingBytes: trailing}
	}
	return ParseResult{Packets: packets, Diagnostic: diagnostic}
}

func ParseFile(path string) ([]Packet, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read CDG file %s: %w", path, err)
	}
	return ParseBytes(raw), nil
}

// ExtractCDGZip returns the first .cdg member of a Media+G zip archive.
func ExtractCDGZip(path string) ([]byte, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, fmt.Errorf("open CDG zip %s: %w", path, err)
	}
	defer archive.Close()
	for _, file := range archive.File {
		if file.FileInfo().IsDir() || !strings.EqualFold(filepath.Ext(file.Name), ".cdg") {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("open %s in %s: %w", file.Name, path, err)
		}
		data, readErr := io.ReadAll(reader)
		closeErr := reader.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read %s in %s: %w", file.Name, path, readErr)
		}
		if closeErr != nil {
			return nil, closeErr
		}
		return data, nil
	}
	return nil, fmt.Errorf("zip %s contains no .cdg member", path)
}

func ParseFileOrZip(ctx context.Context, path string) ([]Packet, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	default:
	}
	var raw []byte
	var err error
	if strings.EqualFold(filepath.Ext(path), ".zip") {
		raw, err = ExtractCDGZip(path)
		if err != nil {
			err = ZipError{Err: err}
		}
	} else {
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return []Packet{}, nil
	}
	return ParseBytes(raw), nil
}
