// Package qurouterssh collects a small, fixed set of read-only metrics from
// QHora routers over SSH. It never accepts a remote command from callers.
package qurouterssh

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
	Host             string
	Port             int
	User             string
	PrivateKey       []byte
	KnownHosts       ssh.HostKeyCallback
	Timeout          time.Duration
	AllowInsecureKey bool
}

type Interface struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

type WiFiRadio struct {
	Interface string `json:"interface"`
	Channel   int    `json:"channel"`
	Frequency int    `json:"frequency_mhz"`
	Width     string `json:"width"`
}

type ListenerCounts struct {
	TCP int `json:"tcp"`
	UDP int `json:"udp"`
}

type Memory struct {
	TotalKB int64 `json:"total_kb"`
	UsedKB  int64 `json:"used_kb"`
	FreeKB  int64 `json:"free_kb"`
}

type Filesystem struct {
	Mount     string `json:"mount"`
	Type      string `json:"type"`
	ReadOnly  bool   `json:"read_only"`
	SizeKB    int64  `json:"size_kb"`
	UsedKB    int64  `json:"used_kb"`
	Available int64  `json:"available_kb"`
}

type Snapshot struct {
	ObservedAt  time.Time      `json:"observed_at"`
	Uptime      string         `json:"uptime"`
	Load        string         `json:"load"`
	Memory      Memory         `json:"memory"`
	Interfaces  []Interface    `json:"interfaces"`
	WiFi        []WiFiRadio    `json:"wifi"`
	Listeners   ListenerCounts `json:"listeners"`
	Filesystems []Filesystem   `json:"filesystems"`
	Limitations []string       `json:"limitations"`
}

type Collector struct{ config Config }

func New(config Config) (*Collector, error) {
	if config.Host == "" || config.User == "" || len(config.PrivateKey) == 0 {
		return nil, errors.New("host, user, and private key are required")
	}
	if config.Port == 0 {
		config.Port = 22
	}
	if config.Timeout == 0 {
		config.Timeout = 8 * time.Second
	}
	if config.KnownHosts == nil && !config.AllowInsecureKey {
		return nil, errors.New("known-hosts verification is required")
	}
	return &Collector{config: config}, nil
}

// Collect executes only constant commands. The optional PATH prefix is also
// constant and needed on QHora firmware where admin's login PATH omits /sbin.
func (c *Collector) Collect(ctx context.Context) (Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, c.config.Timeout)
	defer cancel()
	key, err := ssh.ParsePrivateKey(c.config.PrivateKey)
	if err != nil {
		return Snapshot{}, fmt.Errorf("parse SSH key: %w", err)
	}
	clientConfig := &ssh.ClientConfig{User: c.config.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(key)}, HostKeyCallback: c.config.KnownHosts, Timeout: c.config.Timeout}
	if clientConfig.HostKeyCallback == nil {
		clientConfig.HostKeyCallback = ssh.InsecureIgnoreHostKey()
	}
	dialer := &net.Dialer{Timeout: c.config.Timeout}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(c.config.Host, strconv.Itoa(c.config.Port)))
	if err != nil {
		return Snapshot{}, fmt.Errorf("connect SSH: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, net.JoinHostPort(c.config.Host, strconv.Itoa(c.config.Port)), clientConfig)
	if err != nil {
		return Snapshot{}, fmt.Errorf("authenticate SSH: %w", err)
	}
	client := ssh.NewClient(sshConn, chans, reqs)
	defer client.Close()

	commands := []struct{ name, command string }{
		{"system", "uptime"},
		{"memory", "free"},
		{"interfaces", "PATH=/usr/bin:/bin:/sbin:/usr/sbin /sbin/ip -br link"},
		{"wifi", "PATH=/usr/bin:/bin:/sbin:/usr/sbin /usr/bin/iw dev"},
		{"listeners", "PATH=/usr/bin:/bin:/sbin:/usr/sbin /sbin/ss -H -lntu"},
		{"filesystems", "PATH=/usr/bin:/bin:/sbin:/usr/sbin /bin/df -kP; PATH=/usr/bin:/bin:/sbin:/usr/sbin /usr/bin/findmnt -n -o TARGET,FSTYPE,OPTIONS"},
	}
	outputs := make(map[string]string, len(commands))
	for _, item := range commands {
		out, runErr := run(client, item.command)
		if runErr != nil {
			return Snapshot{}, fmt.Errorf("read %s: %w", item.name, runErr)
		}
		outputs[item.name] = out
	}
	result := Snapshot{ObservedAt: time.Now().UTC(), Limitations: []string{"admin SSH account cannot read iptables rules", "wireless and interface data describe current state only"}}
	if err := parseUptime(outputs["system"], &result); err != nil {
		return Snapshot{}, err
	}
	if err := parseMemory(outputs["memory"], &result.Memory); err != nil {
		return Snapshot{}, err
	}
	result.Interfaces = parseInterfaces(outputs["interfaces"])
	result.WiFi = parseWiFi(outputs["wifi"])
	result.Listeners = parseListeners(outputs["listeners"])
	result.Filesystems = parseFilesystems(outputs["filesystems"])
	return result, nil
}

func run(client *ssh.Client, command string) (string, error) {
	session, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer session.Close()
	var stdout, stderr bytes.Buffer
	session.Stdout, session.Stderr = &stdout, &stderr
	err = session.Run(command)
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	if stdout.Len() > 256*1024 {
		return "", errors.New("command output exceeded 256 KiB")
	}
	return stdout.String(), nil
}

func parseUptime(text string, out *Snapshot) error {
	line := strings.TrimSpace(text)
	if line == "" {
		return errors.New("empty uptime response")
	}
	out.Uptime = line
	if i := strings.Index(line, "load average:"); i >= 0 {
		out.Load = strings.TrimSpace(line[i+len("load average:"):])
	}
	return nil
}

func parseMemory(text string, out *Memory) error {
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[0] == "Mem:" {
			var err error
			if out.TotalKB, err = strconv.ParseInt(fields[1], 10, 64); err != nil {
				return err
			}
			if out.UsedKB, err = strconv.ParseInt(fields[2], 10, 64); err != nil {
				return err
			}
			if out.FreeKB, err = strconv.ParseInt(fields[3], 10, 64); err != nil {
				return err
			}
			return nil
		}
	}
	return errors.New("Mem row missing from free output")
}

func parseInterfaces(text string) []Interface {
	var result []Interface
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 {
			result = append(result, Interface{Name: f[0], State: f[1]})
		}
	}
	return result
}

func parseWiFi(text string) []WiFiRadio {
	var result []WiFiRadio
	var current *WiFiRadio
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(strings.TrimSpace(line))
		if len(f) == 0 {
			continue
		}
		if len(f) >= 2 && f[0] == "Interface" {
			result = append(result, WiFiRadio{Interface: f[1]})
			current = &result[len(result)-1]
			continue
		}
		if current == nil {
			continue
		}
		for i := 0; i < len(f); i++ {
			if f[i] == "channel" && i+1 < len(f) {
				current.Channel, _ = strconv.Atoi(f[i+1])
			}
			if strings.HasPrefix(f[i], "(") {
				current.Frequency, _ = strconv.Atoi(strings.TrimPrefix(f[i], "("))
			}
			if f[i] == "width:" && i+1 < len(f) {
				current.Width = f[i+1]
			}
		}
	}
	return result
}

func parseListeners(text string) ListenerCounts {
	var result ListenerCounts
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) > 0 && strings.HasPrefix(f[0], "tcp") {
			result.TCP++
		}
		if len(f) > 0 && strings.HasPrefix(f[0], "udp") {
			result.UDP++
		}
	}
	return result
}

func parseFilesystems(text string) []Filesystem {
	lines := strings.Split(text, "\n")
	var result []Filesystem
	for _, line := range lines {
		f := strings.Fields(line)
		if len(f) < 6 || f[0] == "Filesystem" {
			continue
		}
		size, e1 := strconv.ParseInt(f[1], 10, 64)
		used, e2 := strconv.ParseInt(f[2], 10, 64)
		avail, e3 := strconv.ParseInt(f[3], 10, 64)
		if e1 != nil || e2 != nil || e3 != nil {
			continue
		}
		result = append(result, Filesystem{Mount: f[len(f)-1], SizeKB: size, UsedKB: used, Available: avail})
	}
	for i := 1; i < len(lines); i++ {
		f := strings.Fields(lines[i])
		if len(f) >= 3 {
			for j := range result {
				if result[j].Mount == f[0] {
					result[j].Type = f[1]
					result[j].ReadOnly = strings.Contains(f[2], "ro")
				}
			}
		}
	}
	return result
}
