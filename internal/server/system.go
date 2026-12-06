package server

import (
	"bufio"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"natunnel/internal/version"
)

type SystemInfo struct {
	Version        string `json:"version"`
	UptimeSeconds  int64  `json:"uptime_seconds"`
	Hostname       string `json:"hostname"`
	OS             string `json:"os"`
	Kernel         string `json:"kernel"`
	Arch           string `json:"arch"`
	GoVersion      string `json:"go_version"`
	NumCPU         int    `json:"num_cpu"`
	ControlAddr    string `json:"control_addr"`
	ClientEndpoint string `json:"client_endpoint"`
	AdminAddr      string `json:"admin_addr"`
	PublicBindAddr string `json:"public_bind_addr"`
	DataFile       string `json:"data_file"`
}

type MemoryInfo struct {
	Supported       bool   `json:"supported"`
	TotalBytes      uint64 `json:"total_bytes"`
	UsedBytes       uint64 `json:"used_bytes"`
	ProcessRSSBytes uint64 `json:"process_rss_bytes"`
}

type DiskInfo struct {
	Supported  bool   `json:"supported"`
	Path       string `json:"path"`
	TotalBytes uint64 `json:"total_bytes"`
	UsedBytes  uint64 `json:"used_bytes"`
}

type PortInfo struct {
	Port     int    `json:"port"`
	Addr     string `json:"addr"`
	Process  string `json:"process"`
	Natunnel bool   `json:"natunnel"`
}

type PortsInfo struct {
	Supported bool       `json:"supported"`
	Items     []PortInfo `json:"items"`
}

type SystemSnapshot struct {
	Server SystemInfo `json:"server"`
	Memory MemoryInfo `json:"memory"`
	Disk   DiskInfo   `json:"disk"`
	Ports  PortsInfo  `json:"ports"`
}

func (s *Server) systemSnapshot() SystemSnapshot {
	hostname, _ := os.Hostname()
	clientEndpoint := s.cfg.Server.ClientEndpoint
	if clientEndpoint == "" {
		clientEndpoint = s.cfg.Server.ControlAddr
	}
	snap := SystemSnapshot{
		Server: SystemInfo{
			Version:        version.Version,
			UptimeSeconds:  int64(time.Since(s.startTime).Seconds()),
			Hostname:       hostname,
			OS:             readOSName(),
			Kernel:         readKernel(),
			Arch:           runtime.GOARCH,
			GoVersion:      runtime.Version(),
			NumCPU:         runtime.NumCPU(),
			ControlAddr:    s.cfg.Server.ControlAddr,
			ClientEndpoint: clientEndpoint,
			AdminAddr:      s.cfg.Server.AdminAddr,
			PublicBindAddr: s.cfg.Server.PublicBindAddr,
			DataFile:       s.cfg.Server.DataFile,
		},
		Memory: readMemoryInfo(),
		Disk:   collectDiskInfo(filepath.Dir(s.cfg.Server.DataFile)),
		Ports:  collectPorts(),
	}
	own := map[int]bool{}
	markPort := func(addr string) {
		if _, portStr, err := net.SplitHostPort(addr); err == nil {
			if p, err := strconv.Atoi(portStr); err == nil {
				own[p] = true
			}
		}
	}
	markPort(s.cfg.Server.ControlAddr)
	markPort(s.cfg.Server.AdminAddr)
	for _, ru := range s.rules.List() {
		if ru.Enabled {
			own[ru.PublicPort] = true
		}
	}
	for i := range snap.Ports.Items {
		snap.Ports.Items[i].Natunnel = own[snap.Ports.Items[i].Port]
	}
	return snap
}

func readOSName() string {
	f, err := os.Open("/etc/os-release")
	if err != nil {
		return runtime.GOOS
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			return strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"`)
		}
	}
	return runtime.GOOS
}

func readKernel() string {
	data, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func readMemoryInfo() MemoryInfo {
	info := MemoryInfo{}
	data, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return info
	}
	var totalKB, availKB uint64
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			continue
		}
		switch fields[0] {
		case "MemTotal:":
			totalKB = value
		case "MemAvailable:":
			availKB = value
		}
	}
	if totalKB == 0 {
		return info
	}
	info.Supported = true
	info.TotalBytes = totalKB * 1024
	if availKB <= totalKB {
		info.UsedBytes = (totalKB - availKB) * 1024
	}
	info.ProcessRSSBytes = readProcessRSS()
	return info
}

func readProcessRSS() uint64 {
	data, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "VmRSS:") {
			fields := strings.Fields(line)
			if len(fields) >= 2 {
				if kb, err := strconv.ParseUint(fields[1], 10, 64); err == nil {
					return kb * 1024
				}
			}
		}
	}
	return 0
}

func collectDiskInfo(path string) DiskInfo {
	info := DiskInfo{Path: path}
	var st syscall.Statfs_t
	if err := syscall.Statfs(path, &st); err != nil {
		return info
	}
	total := st.Blocks * uint64(st.Bsize)
	free := st.Bavail * uint64(st.Bsize)
	info.Supported = true
	info.TotalBytes = total
	if free <= total {
		info.UsedBytes = total - free
	}
	return info
}

var portCache struct {
	mu   sync.Mutex
	at   time.Time
	list []PortInfo
}

// collectPorts lists system-wide TCP listen ports. Supported on Linux only.
func collectPorts() PortsInfo {
	if runtime.GOOS != "linux" {
		return PortsInfo{Supported: false}
	}
	portCache.mu.Lock()
	defer portCache.mu.Unlock()
	if time.Since(portCache.at) > 5*time.Second {
		portCache.list = readListeningPorts()
		portCache.at = time.Now()
	}
	items := make([]PortInfo, len(portCache.list))
	copy(items, portCache.list)
	return PortsInfo{Supported: true, Items: items}
}

func readListeningPorts() []PortInfo {
	inodeProc := map[string]string{}
	entries, err := os.ReadDir("/proc")
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || !isDigits(entry.Name()) {
				continue
			}
			pidDir := filepath.Join("/proc", entry.Name())
			comm, err := os.ReadFile(filepath.Join(pidDir, "comm"))
			if err != nil {
				continue
			}
			name := strings.TrimSpace(string(comm))
			fdDir := filepath.Join(pidDir, "fd")
			fds, err := os.ReadDir(fdDir)
			if err != nil {
				continue
			}
			for _, fd := range fds {
				link, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
				if err != nil || !strings.HasPrefix(link, "socket:[") {
					continue
				}
				inode := strings.TrimSuffix(strings.TrimPrefix(link, "socket:["), "]")
				if _, exists := inodeProc[inode]; !exists {
					inodeProc[inode] = name
				}
			}
		}
	}
	seen := map[string]struct{}{}
	var ports []PortInfo
	for _, file := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
		f, err := os.Open(file)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		scanner.Scan()
		for scanner.Scan() {
			fields := strings.Fields(scanner.Text())
			if len(fields) < 10 || fields[3] != "0A" {
				continue
			}
			local := fields[1]
			idx := strings.LastIndexByte(local, ':')
			if idx < 0 {
				continue
			}
			port, err := strconv.ParseUint(local[idx+1:], 16, 16)
			if err != nil {
				continue
			}
			addr := decodeProcAddr(local[:idx])
			key := addr + ":" + strconv.Itoa(int(port))
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			ports = append(ports, PortInfo{Port: int(port), Addr: addr, Process: inodeProc[fields[9]]})
		}
		f.Close()
	}
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].Port != ports[j].Port {
			return ports[i].Port < ports[j].Port
		}
		return ports[i].Addr < ports[j].Addr
	})
	return ports
}

func decodeProcAddr(hexAddr string) string {
	switch len(hexAddr) {
	case 8:
		b := make([]byte, 4)
		for i := 0; i < 4; i++ {
			v, err := strconv.ParseUint(hexAddr[i*2:i*2+2], 16, 8)
			if err != nil {
				return ""
			}
			b[3-i] = byte(v)
		}
		return net.IP(b).String()
	case 32:
		b := make([]byte, 16)
		for w := 0; w < 4; w++ {
			word := hexAddr[w*8 : w*8+8]
			for i := 0; i < 4; i++ {
				v, err := strconv.ParseUint(word[i*2:i*2+2], 16, 8)
				if err != nil {
					return ""
				}
				b[w*4+3-i] = byte(v)
			}
		}
		return net.IP(b).String()
	default:
		return ""
	}
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
