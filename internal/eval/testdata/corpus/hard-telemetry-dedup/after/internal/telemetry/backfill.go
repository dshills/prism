package telemetry

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

// backfillChunk is how many buffered readings are stored at a time.
const backfillChunk = 500

// HandleBackfill takes the readings a device buffered while it was offline,
// as CSV rows of device_id,metric,unix_seconds,value with an optional
// header row. Devices upload the buffer when they reconnect, and the
// buffer starts before the connection dropped, so it repeats readings
// that were sent live.
func (in *Ingester) HandleBackfill(w http.ResponseWriter, r *http.Request) {
	device, ok := in.device(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	cr := csv.NewReader(io.LimitReader(r.Body, 16<<20))
	cr.FieldsPerRecord = 4
	cr.ReuseRecord = true

	total := 0
	var batch []Reading
	for row := 1; ; row++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			in.respond(w, device, total, &badReading{err.Error()})
			return
		}
		if row == 1 && rec[0] == "device_id" {
			continue
		}
		rd, err := parseRow(rec)
		if err != nil {
			in.respond(w, device, total, &badReading{fmt.Sprintf("row %d: %v", row, err)})
			return
		}
		batch = append(batch, rd)
		if len(batch) == backfillChunk {
			n, err := in.accept(r.Context(), device, batch)
			total += n
			if err != nil {
				in.respond(w, device, total, err)
				return
			}
			batch = nil
		}
	}
	n, err := in.accept(r.Context(), device, batch)
	in.respond(w, device, total+n, err)
}

func parseRow(rec []string) (Reading, error) {
	sec, err := strconv.ParseInt(rec[2], 10, 64)
	if err != nil {
		return Reading{}, fmt.Errorf("bad time %q", rec[2])
	}
	val, err := strconv.ParseFloat(rec[3], 64)
	if err != nil {
		return Reading{}, fmt.Errorf("bad value %q", rec[3])
	}
	return Reading{
		DeviceID: rec[0],
		Metric:   rec[1],
		At:       time.Unix(sec, 0),
		Value:    val,
	}, nil
}
