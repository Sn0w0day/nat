package server

import "sync/atomic"

type Stats struct {
	activeConns atomic.Int64
	totalConns  atomic.Uint64
	bytesIn     atomic.Uint64
	bytesOut    atomic.Uint64
}

type StatsSnapshot struct {
	ActiveConns int64  `json:"active_conns"`
	TotalConns  uint64 `json:"total_conns"`
	BytesIn     uint64 `json:"bytes_in"`
	BytesOut    uint64 `json:"bytes_out"`
}

func (s *Stats) Snapshot() StatsSnapshot {
	return StatsSnapshot{
		ActiveConns: s.activeConns.Load(),
		TotalConns:  s.totalConns.Load(),
		BytesIn:     s.bytesIn.Load(),
		BytesOut:    s.bytesOut.Load(),
	}
}
