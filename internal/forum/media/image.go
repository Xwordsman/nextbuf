package media

import (
	"encoding/binary"
	"io"
)

const MaxImagePixels = 8_000_000

func AnimatedPNG(source io.ReadSeeker) bool {
	if _, err := source.Seek(8, io.SeekStart); err != nil {
		return false
	}
	var header [8]byte
	for {
		if _, err := io.ReadFull(source, header[:]); err != nil {
			return false
		}
		switch string(header[4:]) {
		case "acTL":
			return true
		case "IDAT", "IEND":
			return false
		}
		if _, err := source.Seek(int64(binary.BigEndian.Uint32(header[:4]))+4, io.SeekCurrent); err != nil {
			return false
		}
	}
}

func AnimatedWebP(source io.ReadSeeker) bool {
	if _, err := source.Seek(12, io.SeekStart); err != nil {
		return false
	}
	var header [9]byte
	_, err := io.ReadFull(source, header[:])
	return err == nil && string(header[:4]) == "VP8X" && header[8]&0x02 != 0
}
