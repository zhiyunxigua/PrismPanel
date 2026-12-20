package host

import (
	"PrismPanel-daemon/sessionproto"
	"strings"
	"testing"
	"time"
)

func TestFullReplayDoesNotBlockExit(t *testing.T) {
	h := newHost(sessionproto.State{}, nil, "")
	for i := 0; i < replayLimit; i++ {
		h.publish("stdout", "line")
	}
	ch, cancel := h.subscribe(0)
	defer cancel()
	for i := 0; i < replayLimit*3; i++ {
		h.publish("stdout", "live")
	}
	h.Finish(nil)
	var last sessionproto.Frame
	for frame := range ch {
		last = frame
	}
	if last.Type != sessionproto.TypeExit {
		t.Fatal("slow subscriber lost exit frame")
	}
	ready := make(chan struct{})
	go func() {
		late, stop := h.subscribe(0)
		defer stop()
		var n int
		for frame := range late {
			last = frame
			n++
		}
		if n != replayLimit+1 || last.Type != sessionproto.TypeExit {
			t.Error("late subscriber missing replay or exit")
		}
		close(ready)
	}()
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("late subscription deadlocked")
	}
}

func TestLongLineDoesNotStopReader(t *testing.T) {
	h := newHost(sessionproto.State{}, nil, "")
	h.scan("stdout", strings.NewReader(strings.Repeat("x", 1024*1024+1)+"\nnext-log\r\n"))
	if len(h.lines) != 3 || h.lines[1].Stream != "system" || string(h.lines[2].ContentBytes) != "next-log" {
		t.Fatalf("frames=%d", len(h.lines))
	}
}
