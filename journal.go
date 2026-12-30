package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"log"
	"os"
)

func openJournal(path string) (*state, *os.File, error) {
	f, err := openExclusive(path)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot open %s for exclusive writing: %w", path, err)
	}
	var fault error
	s := newState(func(e event) error {
		// A failed sync has an unknown outcome. Never append over an uncertain tail.
		if fault != nil {
			return fault
		}
		data, err := json.Marshal(e)
		if err != nil {
			return err
		}
		if _, fault = fmt.Fprintf(f, "%08x %s\n", crc32.ChecksumIEEE(data), data); fault == nil {
			fault = f.Sync()
		}
		if fault != nil {
			log.Printf("Journal unavailable. Restore storage and restart: %v", fault)
		}
		return fault
	})
	if err = replay(f, s); err == nil {
		_, err = f.Seek(0, io.SeekEnd)
	}
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	return s, f, nil
}

func replay(f *os.File, s *state) error {
	reader := bufio.NewReader(f)
	var offset int64
	for {
		line, err := reader.ReadSlice('\n')
		if err == io.EOF {
			if len(line) > 0 && offset == 0 {
				return fmt.Errorf("no complete journal record in %s, refusing to truncate", f.Name())
			}
			if len(line) > 0 {
				return f.Truncate(offset)
			}
			return nil
		}
		if err != nil {
			return err
		}
		sum, data, ok := bytes.Cut(line[:len(line)-1], []byte(" "))
		var e event
		if !ok || string(sum) != fmt.Sprintf("%08x", crc32.ChecksumIEEE(data)) || json.Unmarshal(data, &e) != nil {
			return fmt.Errorf("corrupt journal at byte %d", offset)
		}
		if err := s.restore(e); err != nil {
			return fmt.Errorf("journal at byte %d: %w", offset, err)
		}
		offset += int64(len(line))
	}
}
