//go:build !unix

package main

import (
	"sync"
	"testing"
	"time"

	pb "github.com/anasaljboor/tazsh/gen/go/tazsh/v1"
)

func TestPollResizeOnePerChange(t *testing.T) {
	sizes := []*pb.TerminalSize{{Cols: 80, Rows: 24}, {Cols: 80, Rows: 24}, nil, {Cols: 100, Rows: 30}, {Cols: 100, Rows: 30}, {Cols: 120, Rows: 30}}
	var mu sync.Mutex
	var got []*pb.TerminalSize
	next := 0
	size := func() *pb.TerminalSize { // the start size, then one value per tick; the last one repeats
		mu.Lock()
		defer mu.Unlock()
		z := sizes[min(next, len(sizes)-1)]
		next++
		return z
	}
	stop := pollResize(size, time.Millisecond, func() {}, func(z *pb.TerminalSize) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, z)
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := next
		mu.Unlock()
		if n > len(sizes)+5 || time.Now().After(deadline) {
			break
		}
		time.Sleep(time.Millisecond)
	}
	stop()
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0].GetCols() != 100 || got[1].GetCols() != 120 {
		t.Errorf("resized with %v, want 100x30 then 120x30 (a nil size is not a change)", got)
	}
}
