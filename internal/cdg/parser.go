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
	}
	return false
}

type ZipError struct{ Err error }

func (e ZipError) Error() string { return e.Err.Error() }
func (e ZipError) Unwrap() error { return e.Err }

func ParseBytes(raw []byte) []Packet {
	packets := make([]Packet, len(raw)/PacketSize)
	for i := range packets {
		off := i * PacketSize
		copy(packets[i].Data[:], raw[off+4:off+20])
		packets[i].Command, packets[i].Instruction = raw[off], raw[off+1]
	}
	return packets
}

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
		_ = reader.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read %s in %s: %w", file.Name, path, readErr)
		}
		return data, nil
	}
	return nil, fmt.Errorf("zip %s contains no .cdg member", path)
}

func ParseFileOrZip(ctx context.Context, path string) ([]Packet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var raw []byte
	var err error
	if strings.EqualFold(filepath.Ext(path), ".zip") {
		if raw, err = ExtractCDGZip(path); err != nil {
			err = ZipError{Err: err}
		}
	} else {
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	return ParseBytes(raw), nil
}
