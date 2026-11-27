// Package qtassh exposes bounded, read-only QNAP system probes over SSH.
package qtassh

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

type Config struct {
	Host       string
	Port       int
	User       string
	PrivateKey []byte
	KnownHosts ssh.HostKeyCallback
	Timeout    time.Duration
}

type Snapshot struct {
	ObservedAt  time.Time    `json:"observed_at"`
	Uptime      string       `json:"uptime"`
	Load        string       `json:"load"`
	Memory      Memory       `json:"memory"`
	Filesystems []Filesystem `json:"filesystems"`
	RAID        []string     `json:"raid"`
	Limitations []string     `json:"limitations"`
}
type Memory struct {
	TotalKB int64 `json:"total_kb"`
	UsedKB  int64 `json:"used_kb"`
	FreeKB  int64 `json:"free_kb"`
}
type Filesystem struct {
	Device      string `json:"device"`
	Mount       string `json:"mount"`
	SizeKB      int64  `json:"size_kb"`
	UsedKB      int64  `json:"used_kb"`
	AvailableKB int64  `json:"available_kb"`
	UsePercent  string `json:"use_percent"`
}
type Collector struct{ config Config }

func New(c Config) (*Collector, error) {
	if c.Host == "" || c.User == "" || len(c.PrivateKey) == 0 || c.KnownHosts == nil {
		return nil, errors.New("host, user, private key, and known-hosts verification are required")
	}
	if c.Port == 0 {
		c.Port = 22
	}
	if c.Timeout <= 0 {
		c.Timeout = 8 * time.Second
	}
	return &Collector{config: c}, nil
}

func (c *Collector) Collect(ctx context.Context) (Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, c.config.Timeout)
	defer cancel()
	key, err := ssh.ParsePrivateKey(c.config.PrivateKey)
	if err != nil {
		return Snapshot{}, fmt.Errorf("parse SSH key: %w", err)
	}
	address := net.JoinHostPort(c.config.Host, strconv.Itoa(c.config.Port))
	conn, err := (&net.Dialer{Timeout: c.config.Timeout}).DialContext(ctx, "tcp", address)
	if err != nil {
		return Snapshot{}, fmt.Errorf("connect QTS SSH: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	cc, chans, reqs, err := ssh.NewClientConn(conn, address, &ssh.ClientConfig{User: c.config.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(key)}, HostKeyCallback: c.config.KnownHosts, Timeout: c.config.Timeout})
	if err != nil {
		return Snapshot{}, fmt.Errorf("authenticate QTS SSH: %w", err)
	}
	client := ssh.NewClient(cc, chans, reqs)
	defer client.Close()
	commands := []struct{ name, command string }{{"uptime", "uptime"}, {"memory", "free"}, {"filesystems", "df -kP"}, {"raid", "cat /proc/mdstat"}}
	values := map[string]string{}
	for _, item := range commands {
		out, e := run(client, item.command)
		if e != nil {
			return Snapshot{}, fmt.Errorf("read QTS %s: %w", item.name, e)
		}
		values[item.name] = out
	}
	result := Snapshot{ObservedAt: time.Now().UTC(), Uptime: strings.TrimSpace(values["uptime"]), RAID: parseRAID(values["raid"]), Limitations: []string{"SMART attributes and QTS volume health are not exposed by these fixed SSH probes", "RAID member state is raw mdstat text; QNAP bitmap details are not interpreted"}}
	if i := strings.Index(result.Uptime, "load average:"); i >= 0 {
		result.Load = strings.TrimSpace(result.Uptime[i+len("load average:"):])
	}
	if err := parseMemory(values["memory"], &result.Memory); err != nil {
		return Snapshot{}, err
	}
	result.Filesystems = parseFilesystems(values["filesystems"])
	return result, nil
}

func run(client *ssh.Client, command string) (string, error) {
	s, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer s.Close()
	var out, stderr bytes.Buffer
	s.Stdout = &out
	s.Stderr = &stderr
	if err = s.Run(command); err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if out.Len() > 256*1024 {
		return "", errors.New("command output exceeded 256 KiB")
	}
	return out.String(), nil
}

func parseMemory(raw string, out *Memory) error {
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[0] == "Mem:" {
			var e error
			if out.TotalKB, e = strconv.ParseInt(f[1], 10, 64); e != nil {
				return e
			}
			if out.UsedKB, e = strconv.ParseInt(f[2], 10, 64); e != nil {
				return e
			}
			if out.FreeKB, e = strconv.ParseInt(f[3], 10, 64); e != nil {
				return e
			}
			return nil
		}
	}
	return errors.New("QTS free output has no Mem row")
}
func parseFilesystems(raw string) []Filesystem {
	var result []Filesystem
	for i, line := range strings.Split(raw, "\n") {
		if i == 0 {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 6 {
			continue
		}
		size, e1 := strconv.ParseInt(f[1], 10, 64)
		used, e2 := strconv.ParseInt(f[2], 10, 64)
		avail, e3 := strconv.ParseInt(f[3], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil {
			continue
		}
		result = append(result, Filesystem{Device: f[0], Mount: f[len(f)-1], SizeKB: size, UsedKB: used, AvailableKB: avail, UsePercent: f[4]})
	}
	return result
}
func parseRAID(raw string) []string {
	var rows []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "md") || strings.Contains(line, "[UU") || strings.Contains(line, "[_U") || strings.Contains(line, "[U_") || strings.Contains(line, "recovery") || strings.Contains(line, "resync") {
			rows = append(rows, line)
		}
	}
	return rows
}
