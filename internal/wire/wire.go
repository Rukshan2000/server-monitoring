// Package wire holds the types the agent sends to the server.
// Sizes are bytes; *_usage, *_user and similar are percentages; counters are per-second rates.
package wire

import "time"

type Sample struct {
	TS            time.Time      `json:"ts"`
	CPU           CPU            `json:"cpu"`
	Memory        Memory         `json:"memory"`
	Disks         []Disk         `json:"disks"`
	Net           []Iface        `json:"net"`
	TCPStates     map[string]int `json:"tcp_states"`
	UptimeSeconds int64          `json:"uptime_seconds"`
	ProcessCount  int            `json:"process_count"`
	Processes     []Process      `json:"processes"` // top consumers only
}

type CPU struct {
	Usage  float64 `json:"usage"`
	User   float64 `json:"user"`
	System float64 `json:"system"`
	Idle   float64 `json:"idle"`
	IOWait float64 `json:"iowait"`
	Cores  int     `json:"cores"`
	MHz    float64 `json:"mhz,omitempty"` // 0 when the kernel does not report it
	Load1  float64 `json:"load1"`
	Load5  float64 `json:"load5"`
	Load15 float64 `json:"load15"`
}

type Memory struct {
	Total     uint64 `json:"total"`
	Used      uint64 `json:"used"` // total - available
	Available uint64 `json:"available"`
	Free      uint64 `json:"free"`
	Cached    uint64 `json:"cached"`
	Buffers   uint64 `json:"buffers"`
	SwapTotal uint64 `json:"swap_total"`
	SwapUsed  uint64 `json:"swap_used"`
}

type Disk struct {
	Mount       string  `json:"mount"`
	Device      string  `json:"device"`
	FSType      string  `json:"fstype"`
	Total       uint64  `json:"total_bytes"`
	Used        uint64  `json:"used_bytes"`
	Free        uint64  `json:"free_bytes"` // available to unprivileged users
	InodesTotal uint64  `json:"inodes_total"`
	InodesUsed  uint64  `json:"inodes_used"`
	ReadOps     float64 `json:"read_ops"`
	WriteOps    float64 `json:"write_ops"`
	ReadBytes   float64 `json:"read_bytes"`
	WriteBytes  float64 `json:"write_bytes"`
	IOUtil      float64 `json:"io_util"`
}

type Iface struct {
	Name      string  `json:"iface"`
	RxBytes   float64 `json:"rx_bytes"`
	TxBytes   float64 `json:"tx_bytes"`
	RxPackets float64 `json:"rx_packets"`
	TxPackets float64 `json:"tx_packets"`
	RxErrors  float64 `json:"rx_errors"`
	TxErrors  float64 `json:"tx_errors"`
	RxDropped float64 `json:"rx_dropped"`
	TxDropped float64 `json:"tx_dropped"`
}

// Process deliberately has no command line or environment: those leak secrets.
type Process struct {
	PID           int     `json:"pid"`
	Name          string  `json:"name"`
	State         string  `json:"state"`
	CPU           float64 `json:"cpu"` // percent of one core
	RSS           uint64  `json:"rss"`
	UptimeSeconds int64   `json:"uptime_seconds"`
}

type SystemInfo struct {
	Hostname       string   `json:"hostname"`
	OS             string   `json:"os"`
	Kernel         string   `json:"kernel"`
	Arch           string   `json:"arch"`
	BootTime       int64    `json:"boot_time"`
	IPs            []string `json:"ips"`
	CPUModel       string   `json:"cpu_model,omitempty"`
	Cores          int      `json:"cores"`
	MemoryTotal    uint64   `json:"memory_total"`
	Virtualization string   `json:"virtualization,omitempty"`
}

// Limits the server enforces on one ingest request.
const (
	MaxBatch     = 100
	MaxDevices   = 256 // disks or interfaces per sample
	MaxProcesses = 64
)

type EnrollRequest struct {
	Token    string     `json:"token"` // single-use enrollment token
	AgentUID string     `json:"agent_uid"`
	Version  string     `json:"version"`
	System   SystemInfo `json:"system"`
}

type EnrollResponse struct {
	ServerID int64  `json:"server_id"`
	Token    string `json:"token"` // long-lived agent token
}

type Batch struct {
	Version string      `json:"version"`
	System  *SystemInfo `json:"system,omitempty"` // sent at start and then hourly
	Samples []Sample    `json:"samples"`
	// Services holds the current state of the units the server asked about.
	Services []ServiceStatus `json:"services,omitempty"`
	Health   *Health         `json:"health,omitempty"` // sent at start and then every few minutes
	Logins   []Login         `json:"logins,omitempty"` // successful SSH logins since the last batch
}

// Login is one accepted SSH login.
type Login struct {
	At     time.Time `json:"at"`
	User   string    `json:"user"`
	IP     string    `json:"ip"`
	Method string    `json:"method"`
	Key    string    `json:"key,omitempty"` // public key fingerprint
}

const MaxLogins = 50

// Health is the security and database state of a host. Empty strings and null mean
// the agent could not determine the value, which is not the same as "fine".
type Health struct {
	Firewall        string     `json:"firewall"` // ufw, firewalld or nftables; "" when none was detected
	FirewallActive  bool       `json:"firewall_active"`
	SSHRootLogin    string     `json:"ssh_root_login"`
	SSHPasswordAuth string     `json:"ssh_password_auth"`
	FailedLogins    *int       `json:"failed_logins_24h"`
	Updates         *int       `json:"updates"`
	SecurityUpdates *int       `json:"security_updates"`
	RebootRequired  bool       `json:"reboot_required"`
	PublicPorts     []int      `json:"public_ports"` // listening beyond loopback
	Databases       []Database `json:"databases"`
}

// Database is a database server found listening on its usual port.
type Database struct {
	Engine    string  `json:"engine"`
	Port      int     `json:"port"`
	Up        bool    `json:"up"` // accepted a TCP connection
	LatencyMS float64 `json:"latency_ms"`
	Public    bool    `json:"public"`
}

const (
	MaxPorts     = 512
	MaxDatabases = 16
)

type IngestResponse struct {
	Accepted int `json:"accepted"`
	Skipped  int `json:"skipped"` // outside the accepted time range
	// Settings the agent applies. Units are only ever passed to "systemctl show".
	Interval int      `json:"interval_seconds"`
	Services []string `json:"services"`
}

type ServiceStatus struct {
	Unit         string     `json:"unit"`
	ActiveState  string     `json:"active_state"`
	SubState     string     `json:"sub_state"`
	RestartCount *int       `json:"restart_count,omitempty"`
	ChangedAt    *time.Time `json:"state_changed_at,omitempty"`
}
