package storage

import (
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"time"
)

// Superblock — поля суперблока ext2/3/4, которые нужны диагностике.
// Читается напрямую (смещение 1024), без dumpe2fs: меньше зависимостей.
// Смещения — по описанию формата ext4 в документации ядра
// (Documentation/filesystems/ext4/super.rst); проверено тестом на образе mkfs.ext4.
type Superblock struct {
	Label        string
	State        uint16 // 1 = clean, 2 = errors
	Errors       uint16 // 1 continue, 2 remount-ro, 3 panic
	MntCount     uint16
	MaxMntCount  int16
	LastCheck    time.Time
	Compat       uint32
	Incompat     uint32
	ROCompat     uint32
	ErrorCount   uint32
	MountOpts    string
	BlockSizeLog uint32
}

const (
	compatHasJournal   = 0x4
	compatOrphanFile   = 0x1000
	incompat64bit      = 0x80
	roCompatMetaCsum   = 0x400
	stateErrorsBit     = 0x2
	ErrorsRemountRO    = 2
	superblockOffset   = 1024
	superblockReadSize = 1024
)

func ReadSuperblock(dev string) (*Superblock, error) {
	f, err := os.Open(dev)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, superblockReadSize)
	if _, err := f.ReadAt(b, superblockOffset); err != nil {
		return nil, err
	}
	return parseSuperblock(b)
}

func parseSuperblock(b []byte) (*Superblock, error) {
	le := binary.LittleEndian
	if le.Uint16(b[0x38:]) != 0xEF53 {
		return nil, errors.New("не ext2/3/4 (нет сигнатуры 0xEF53)")
	}
	s := &Superblock{
		BlockSizeLog: le.Uint32(b[0x18:]),
		MntCount:     le.Uint16(b[0x34:]),
		MaxMntCount:  int16(le.Uint16(b[0x36:])),
		State:        le.Uint16(b[0x3A:]),
		Errors:       le.Uint16(b[0x3C:]),
		LastCheck:    time.Unix(int64(le.Uint32(b[0x40:])), 0),
		Compat:       le.Uint32(b[0x5C:]),
		Incompat:     le.Uint32(b[0x60:]),
		ROCompat:     le.Uint32(b[0x64:]),
		Label:        cstr(b[0x78 : 0x78+16]),
		ErrorCount:   le.Uint32(b[0x194:]),
		MountOpts:    cstr(b[0x200 : 0x200+64]),
	}
	return s, nil
}

func cstr(b []byte) string {
	if i := strings.IndexByte(string(b), 0); i >= 0 {
		b = b[:i]
	}
	return string(b)
}

func (s *Superblock) HasJournal() bool   { return s.Compat&compatHasJournal != 0 }
func (s *Superblock) OrphanFile() bool   { return s.Compat&compatOrphanFile != 0 }
func (s *Superblock) Is64bit() bool      { return s.Incompat&incompat64bit != 0 }
func (s *Superblock) MetadataCsum() bool { return s.ROCompat&roCompatMetaCsum != 0 }
func (s *Superblock) Dirty() bool        { return s.State&stateErrorsBit != 0 || s.ErrorCount > 0 }
