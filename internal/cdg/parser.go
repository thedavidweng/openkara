package cdg

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	PacketSize = 24
	CommandCDG = 0x09
	// MaxGraphicsBytes bounds one CD+G stream. At 300 packets per second this
	// still covers more than an hour of graphics.
	MaxGraphicsBytes int64 = 32 << 20
)

var ErrGraphicsTooLarge = errors.New("CD+G graphics exceed 32 MiB")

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

func readGraphicsLimited(reader io.Reader, size int64) ([]byte, error) {
	if size > MaxGraphicsBytes {
		return nil, ErrGraphicsTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(reader, MaxGraphicsBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxGraphicsBytes {
		return nil, ErrGraphicsTooLarge
	}
	return data, nil
}

func readGraphicsFileLimited(file *os.File, size int64) ([]byte, error) {
	return readGraphicsLimited(file, size)
}

func ExtractCDGZip(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	data, err := ExtractCDGZipReader(file, info.Size())
	if err != nil {
		return nil, fmt.Errorf("open CDG zip %s: %w", path, err)
	}
	return data, nil
}

// ExtractCDGZipReader extracts the first CDG member from a zip opened through
// any random-access reader, including a remote object cache reader.
func ExtractCDGZipReader(reader io.ReaderAt, size int64) ([]byte, error) {
	archive, err := zip.NewReader(reader, size)
	if err != nil {
		return nil, err
	}
	for _, file := range archive.File {
		if file.FileInfo().IsDir() || !strings.EqualFold(filepath.Ext(file.Name), ".cdg") {
			continue
		}
		if int64(file.UncompressedSize64) > MaxGraphicsBytes {
			return nil, fmt.Errorf("%s in CDG zip: %w", file.Name, ErrGraphicsTooLarge)
		}
		member, err := file.Open()
		if err != nil {
			return nil, fmt.Errorf("open %s in CDG zip: %w", file.Name, err)
		}
		data, readErr := readGraphicsLimited(member, int64(file.UncompressedSize64))
		_ = member.Close()
		if readErr != nil {
			return nil, fmt.Errorf("read %s in CDG zip: %w", file.Name, readErr)
		}
		return data, nil
	}
	return nil, errors.New("zip contains no .cdg member")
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
		var file *os.File
		file, err = os.Open(path)
		if err == nil {
			var info os.FileInfo
			info, err = file.Stat()
			if err == nil {
				if !info.Mode().IsRegular() {
					err = fmt.Errorf("CDG path %s is not a regular file", path)
				} else {
					raw, err = readGraphicsFileLimited(file, info.Size())
				}
			}
			_ = file.Close()
		}
	}
	if err != nil {
		return nil, err
	}
	return ParseBytes(raw), nil
}
