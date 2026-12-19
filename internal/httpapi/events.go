package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"devices-api/internal/device"
)

type stateChangeResponse struct {
	DeviceID      string       `json:"deviceId"`
	PreviousState device.State `json:"previousState"`
	NewState      device.State `json:"newState"`
}

func (a *API) events(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed("GET")(w, r)
		return
	}
	sub, err := a.hub.Subscribe()
	if err != nil {
		(&apiError{503, "subscriptions_unavailable", "Subscriptions are unavailable."}).write(w)
		return
	}
	defer sub.Cancel()

	rc := http.NewResponseController(w)
	write := func(frame string) error {
		if err := rc.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		defer func() {
			a.checkDeadline(r.Context(), "clear SSE write deadline", rc.SetWriteDeadline(time.Time{}))
		}()
		if _, err := fmt.Fprint(w, frame); err != nil {
			return err
		}
		return rc.Flush()
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	if err := write(": connected\n\n"); err != nil {
		return
	}
	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-sub.Done:
			return
		case change, ok := <-sub.Events:
			if !ok {
				return
			}
			select {
			case <-sub.Done:
				return
			default:
			}
			if change.BrandsChanged {
				if err := write("event: brands.changed\ndata: {}\n\n"); err != nil {
					return
				}
				continue
			}
			data, err := json.Marshal(stateChangeResponse{change.DeviceID, change.PreviousState, change.NewState})
			if err != nil || write("event: device.state.changed\ndata: "+string(data)+"\n\n") != nil {
				return
			}
		case <-heartbeat.C:
			if err := write(": heartbeat\n\n"); err != nil {
				return
			}
		}
	}
}
