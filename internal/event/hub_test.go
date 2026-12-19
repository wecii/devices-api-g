package event

import (
	"sync"
	"testing"

	"devices-api/internal/device"
)

func TestBackpressureAndClose(t *testing.T) {
	hub := NewHub(2, 1)
	slow, _ := hub.Subscribe()
	fast, _ := hub.Subscribe()
	if _, err := hub.Subscribe(); err == nil {
		t.Fatal("subscriber capacity was not enforced")
	}
	first := device.StateChange{DeviceID: "id", PreviousState: device.Available, NewState: device.InUse}
	second := device.StateChange{DeviceID: "id", PreviousState: device.InUse, NewState: device.Inactive}
	hub.Publish(first)
	if got := <-fast.Events; got.StateChange != first || got.BrandsChanged {
		t.Fatalf("first event = %+v", got)
	}
	hub.Publish(second)
	select {
	case <-slow.Done:
	default:
		t.Fatal("slow subscriber was not disconnected")
	}
	if got := <-fast.Events; got.StateChange != second || got.BrandsChanged {
		t.Fatalf("second event = %+v", got)
	}
	slow.Cancel()
	hub.Close()
	<-fast.Done
	if _, ok := <-fast.Events; ok {
		t.Fatal("stream was not closed")
	}
	if _, err := hub.Subscribe(); err == nil {
		t.Fatal("closed hub accepted a subscriber")
	}
}

func TestConcurrentHubLifecycle(t *testing.T) {
	hub := NewHub(32, 2)
	var workers sync.WaitGroup
	for range 16 {
		workers.Go(func() {
			for range 100 {
				sub, err := hub.Subscribe()
				if err == nil {
					hub.Publish(device.StateChange{})
					sub.Cancel()
					sub.Cancel()
				}
			}
		})
	}
	workers.Go(hub.Close)
	workers.Wait()
}
