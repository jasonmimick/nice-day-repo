package main

import (
	"syscall"
	"time"
)

// minHold is the shortest time an item stays in the lot, whatever the disk limit.
const minHold = 24 * time.Hour

// diskUsed returns how full the filesystem holding path is, in percent, the way df
// reports it. Tests replace it.
var diskUsed = func(path string) (int, error) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return 0, err
	}
	used := uint64(st.Blocks) - uint64(st.Bfree)
	total := used + uint64(st.Bavail)
	if total == 0 {
		return 0, nil
	}
	return int((used*100 + total - 1) / total), nil
}

// Early lists the entries that may be deleted before the holding period ends when the
// disk is over its limit: held at least minHold, oldest first.
func (l Lot) Early() ([]Entry, error) {
	es, err := l.Entries()
	var out []Entry
	for _, e := range es {
		if time.Since(e.Towed) >= minHold {
			out = append(out, e)
		}
	}
	return out, err
}

// CrushForSpace deletes entries from Early until the lot's disk is at or under limit
// percent. The caller holds the lock.
func (l Lot) CrushForSpace(limit int, done func(Entry)) error {
	es, err := l.Early()
	if err != nil {
		return err
	}
	for _, e := range es {
		used, err := diskUsed(l.dir)
		if err != nil || used <= limit {
			return err
		}
		if err := l.Crush(e); err != nil {
			return err
		}
		done(e)
	}
	return nil
}
