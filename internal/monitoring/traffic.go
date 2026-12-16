package monitoring

import (
	"path/filepath"
	"strconv"
	"time"

	"github.com/lanory/lanory/internal/database"
)

func readCounter(dir, name string) (uint64, bool) {
	raw, ok := readSysfsString(filepath.Join(dir, "statistics"), name)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	return v, err == nil
}

// Keep a start for each averaged interval and a last reading for detecting
// resets, including resets between two minute boundaries.
type counterReading struct {
	at     time.Time
	rx, tx uint64
	index  string
}

type trafficWindow struct {
	start, last counterReading
}

type trafficSampler map[string]trafficWindow

func (s *trafficSampler) sample(links []LinkStatus, refresh time.Duration) map[string]database.TrafficPoint {
	if refresh <= 0 {
		refresh = 30 * time.Second
	}
	points := make(map[string]database.TrafficPoint)
	next := make(trafficSampler, len(links))
	for _, link := range links {
		if !link.countersOK {
			continue
		}
		i := link.Interface
		cur := counterReading{at: i.LastSeen, rx: i.RXBytes, tx: i.TXBytes, index: link.ifIndex}
		w, ok := (*s)[i.Name]
		gap := cur.at.Sub(w.last.at)
		if !ok || gap <= 0 || gap > 2*refresh || cur.index != w.last.index ||
			cur.rx < w.last.rx || cur.tx < w.last.tx {
			next[i.Name] = trafficWindow{start: cur, last: cur}
			continue
		}

		// Allow one second of scheduler jitter, but write at most once per
		// UTC minute even with a very short interface refresh interval.
		elapsed := cur.at.Sub(w.start.at)
		if elapsed >= 59*time.Second && cur.at.Unix()/60 > w.start.at.Unix()/60 {
			points[i.Name] = database.TrafficPoint{
				Timestamp:  cur.at,
				IntervalMS: cur.at.UnixMilli() - w.start.at.UnixMilli(),
				RXBPS:      float64(cur.rx-w.start.rx) * 8 / elapsed.Seconds(),
				TXBPS:      float64(cur.tx-w.start.tx) * 8 / elapsed.Seconds(),
			}
			w.start = cur
		}
		w.last = cur
		next[i.Name] = w
	}
	// Missing ports and unreadable counters must lose their baselines.
	*s = next
	return points
}
