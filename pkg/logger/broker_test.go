package logger

import (
	"errors"
	"fmt"
	"sync"
	"testing"
)

func TestReplayLiveAndSlowReader(t *testing.T) {
	b := NewBroker(2, 200, 1)
	defer b.Close()
	b.Publish("a", "build", "first")
	replay, ch, cancel, err := b.Subscribe("a", 0)
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if len(replay) != 1 || replay[0].Message != "first" {
		t.Fatal(replay)
	}
	b.Publish("a", "build", "second")
	b.Publish("a", "build", "third")
	second := <-ch
	if second.Message != "second" {
		t.Fatal(second)
	}
	if _, ok := <-ch; ok {
		t.Fatal("slow reader was not disconnected")
	}
	replay, _, cancel2, _ := b.Subscribe("a", second.ID)
	defer cancel2()
	if len(replay) != 1 || replay[0].Message != "third" {
		t.Fatal(replay)
	}
}
func TestEvictionBoundsAndShutdown(t *testing.T) {
	b := NewBroker(1, 100, 2)
	_, ch, cancel, _ := b.Subscribe("a", 0)
	for range 20 {
		b.Publish("a", "build", "01234567890123456789")
	}
	if len(b.streams["a"].history) > 2 {
		t.Fatal("unbounded history")
	}
	b.Publish("b", "runtime", "new")
	for range ch {
	}
	cancel()
	cancel()
	if len(b.streams) != 1 {
		t.Fatal("unbounded streams")
	}
	b.Close()
	b.Close()
	if !errors.Is(b.Publish("c", "build", "x"), ErrClosed) {
		t.Fatal("publish after shutdown")
	}
	if _, _, _, err := b.Subscribe("b", 0); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}
func TestConcurrentPublishAndSubscribe(t *testing.T) {
	b := NewBroker(4, 1024, 8)
	defer b.Close()
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 100 {
				key := fmt.Sprint(i % 4)
				b.Publish(key, "runtime", fmt.Sprint(j))
				_, _, cancel, err := b.Subscribe(key, 0)
				if err != nil {
					t.Error(err)
					return
				}
				cancel()
			}
		}()
	}
	wg.Wait()
}

func TestCursorRestartAndRetentionGaps(t *testing.T) {
	b := NewBroker(1, 128, 2)
	defer b.Close()
	b.Publish("a", "build", "first")
	cursor := b.Cursor(1)
	for range 4 {
		b.Publish("a", "build", "large enough output to evict earlier fragments")
	}
	replay, _, cancel, gap, err := b.SubscribeCursor("a", cursor)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if !gap || len(replay) == 0 {
		t.Fatal("missing retention gap")
	}
	newer := NewBroker(1, 128, 2)
	defer newer.Close()
	newer.Publish("a", "build", "after restart")
	replay, _, cancel, gap, err = newer.SubscribeCursor("a", cursor)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if !gap || len(replay) != 1 || replay[0].Message != "after restart" {
		t.Fatal("restart skipped new output")
	}
	b.Publish("b", "build", "eviction")
	_, _, cancel, gap, err = b.SubscribeCursor("a", cursor)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	if !gap {
		t.Fatal("missing eviction gap")
	}
	if _, _, _, _, err := b.SubscribeCursor("a", "invalid"); err == nil {
		t.Fatal("invalid cursor accepted")
	}
}
