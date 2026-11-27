// Package qtscgi reads a small allowlist of QTS status CGI endpoints.
package qtscgi

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	BaseURL   string
	Username  string
	Password  string
	VerifyTLS bool
	CAFile    string
	Timeout   time.Duration
}
type Collector struct {
	config Config
	client *http.Client
}

type System struct {
	ObservedAt         time.Time `json:"observed_at"`
	Model              string    `json:"model,omitempty"`
	Firmware           string    `json:"firmware,omitempty"`
	CPUUsage           string    `json:"cpu_usage,omitempty"`
	TotalMemoryMB      float64   `json:"total_memory_mb,omitempty"`
	FreeMemoryMB       float64   `json:"free_memory_mb,omitempty"`
	Uptime             string    `json:"uptime,omitempty"`
	SystemTemperatureC float64   `json:"system_temperature_c,omitempty"`
	DiskCount          int       `json:"disk_count,omitempty"`
	HDDCount           int       `json:"hdd_count,omitempty"`
	SSDCount           int       `json:"ssd_count,omitempty"`
}
type Storage struct {
	ObservedAt  time.Time `json:"observed_at"`
	Volumes     []Volume  `json:"volumes"`
	Disks       []Disk    `json:"disks"`
	Limitations []string  `json:"limitations"`
}
type Volume struct {
	Index      string `json:"index,omitempty"`
	StatusCode string `json:"status_code,omitempty"`
	Label      string `json:"label,omitempty"`
	Type       string `json:"type,omitempty"`
}
type Disk struct {
	Alias          string `json:"alias,omitempty"`
	Health         string `json:"health,omitempty"`
	StatusCode     string `json:"status_code,omitempty"`
	TemperatureC   string `json:"temperature_c,omitempty"`
	TemperatureF   string `json:"temperature_f,omitempty"`
	LastTestStatus string `json:"last_test_status,omitempty"`
	LastTestTime   string `json:"last_test_time,omitempty"`
}

func New(c Config) (*Collector, error) {
	if c.BaseURL == "" || c.Username == "" || c.Password == "" {
		return nil, errors.New("QTS base URL, username, and password are required")
	}
	base, err := url.Parse(c.BaseURL)
	if err != nil || base.Host == "" || (base.Scheme != "http" && base.Scheme != "https") || base.User != nil || base.RawQuery != "" || base.Fragment != "" || (base.Path != "" && base.Path != "/") {
		return nil, errors.New("QTS base URL must be a root http(s) URL without credentials, query, or fragment")
	}
	if c.Timeout <= 0 {
		c.Timeout = 8 * time.Second
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if base.Scheme == "https" && !c.VerifyTLS {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: true}
	}
	if base.Scheme == "https" && c.VerifyTLS && c.CAFile != "" {
		pem, err := os.ReadFile(c.CAFile)
		if err != nil {
			return nil, fmt.Errorf("read QTS CA bundle: %w", err)
		}
		roots, err := x509.SystemCertPool()
		if err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			return nil, errors.New("QTS CA bundle contains no certificates")
		}
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}
	}
	return &Collector{config: c, client: &http.Client{Timeout: c.Timeout, Transport: transport}}, nil
}

type qdoc struct {
	XMLName    xml.Name `xml:"QDocRoot"`
	AuthPassed string   `xml:"authPassed"`
	AuthSID    string   `xml:"authSid"`
	ErrorValue string   `xml:"errorValue"`
	Model      struct {
		ModelName        string `xml:"modelName"`
		DisplayModelName string `xml:"displayModelName"`
	} `xml:"model"`
	Firmware struct {
		Version string `xml:"version"`
	} `xml:"firmware"`
	CPUUsage    string `xml:"cpu_usage"`
	TotalMemory string `xml:"total_memory"`
	FreeMemory  string `xml:"free_memory"`
	UptimeDay   string `xml:"uptime_day"`
	UptimeHour  string `xml:"uptime_hour"`
	UptimeMin   string `xml:"uptime_min"`
	UptimeSec   string `xml:"uptime_sec"`
	SystemTemp  string `xml:"sys_tempc"`
	DiskCount   string `xml:"disk_num"`
	HDDCount    string `xml:"hdd_disk_num"`
	SSDCount    string `xml:"ssd_disk_num"`
	VolumeIndex struct {
		Rows []struct {
			Index  string `xml:"vol_no"`
			Status string `xml:"vol_status"`
			Label  string `xml:"vol_label"`
			Type   string `xml:"volume_type"`
		} `xml:"row"`
	} `xml:"Volume_Index"`
	DiskInfo struct {
		Entries []struct {
			Alias       string `xml:"Disk_Alias"`
			Health      string `xml:"Health"`
			Status      string `xml:"Disk_Status"`
			Temperature struct {
				C string `xml:"oC"`
				F string `xml:"oF"`
			} `xml:"Temperature"`
			LastTestStatus string `xml:"LastTestSts"`
			LastTestTime   string `xml:"LastTestTime"`
		} `xml:"entry"`
	} `xml:"Disk_Info"`
}

func (c *Collector) CollectSystem(ctx context.Context) (System, error) {
	sid, err := c.login(ctx)
	if err != nil {
		return System{}, err
	}
	defer c.logout(sid)
	doc, err := c.getCGI(ctx, "/cgi-bin/management/manaRequest.cgi", url.Values{"subfunc": {"sysinfo"}}, sid)
	if err != nil {
		return System{}, err
	}
	model := doc.Model.DisplayModelName
	if model == "" {
		model = doc.Model.ModelName
	}
	return System{ObservedAt: time.Now().UTC(), Model: model, Firmware: doc.Firmware.Version, CPUUsage: strings.TrimSpace(doc.CPUUsage), TotalMemoryMB: parseFloat(doc.TotalMemory), FreeMemoryMB: parseFloat(doc.FreeMemory), Uptime: formatUptime(doc.UptimeDay, doc.UptimeHour, doc.UptimeMin, doc.UptimeSec), SystemTemperatureC: parseFloat(doc.SystemTemp), DiskCount: parseInt(doc.DiskCount), HDDCount: parseInt(doc.HDDCount), SSDCount: parseInt(doc.SSDCount)}, nil
}

func (c *Collector) CollectStorage(ctx context.Context) (Storage, error) {
	sid, err := c.login(ctx)
	if err != nil {
		return Storage{}, err
	}
	defer c.logout(sid)
	volume, err := c.getCGI(ctx, "/cgi-bin/disk/disk_manage.cgi", url.Values{"func": {"extra_get"}, "extra_vol_index": {"1"}}, sid)
	if err != nil {
		return Storage{}, err
	}
	smart, err := c.getCGI(ctx, "/cgi-bin/disk/qsmart.cgi", url.Values{"func": {"all_hd_data"}}, sid)
	if err != nil {
		return Storage{}, err
	}
	out := Storage{ObservedAt: time.Now().UTC(), Volumes: []Volume{}, Disks: []Disk{}, Limitations: []string{"Volume query currently covers QTS extra_vol_index 1", "QTS vol_status and Disk_Status values are preserved as firmware codes; unknown codes are not translated", "SMART output is a summary and does not include the full attribute table"}}
	for _, row := range volume.VolumeIndex.Rows {
		out.Volumes = append(out.Volumes, Volume{Index: row.Index, StatusCode: row.Status, Label: row.Label, Type: row.Type})
	}
	for _, row := range smart.DiskInfo.Entries {
		out.Disks = append(out.Disks, Disk{Alias: row.Alias, Health: row.Health, StatusCode: row.Status, TemperatureC: row.Temperature.C, TemperatureF: row.Temperature.F, LastTestStatus: row.LastTestStatus, LastTestTime: row.LastTestTime})
	}
	return out, nil
}

func (c *Collector) login(ctx context.Context) (string, error) {
	form := url.Values{"user": {c.config.Username}, "pwd": {base64.StdEncoding.EncodeToString([]byte(c.config.Password))}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.config.BaseURL, "/")+"/cgi-bin/authLogin.cgi", strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var doc qdoc
	if err = c.doXML(req, &doc); err != nil {
		return "", fmt.Errorf("QTS authentication request failed")
	}
	if doc.AuthPassed != "1" || doc.AuthSID == "" {
		return "", errors.New("QTS authentication rejected; check account, password, or 2FA")
	}
	return doc.AuthSID, nil
}
func (c *Collector) getCGI(ctx context.Context, endpoint string, query url.Values, sid string) (qdoc, error) {
	query.Set("sid", sid)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.config.BaseURL, "/")+endpoint+"?"+query.Encode(), nil)
	if err != nil {
		return qdoc{}, err
	}
	var doc qdoc
	if err = c.doXML(req, &doc); err != nil {
		return qdoc{}, errors.New("QTS CGI request failed")
	}
	if doc.AuthPassed != "1" {
		return qdoc{}, errors.New("QTS CGI session expired or request was rejected")
	}
	return doc, nil
}
func (c *Collector) doXML(req *http.Request, out *qdoc) error {
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("QTS returned HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024+1))
	if err != nil {
		return err
	}
	if len(b) > 512*1024 {
		return errors.New("QTS response exceeded 512 KiB")
	}
	if err = xml.Unmarshal(b, out); err != nil {
		return err
	}
	if out.XMLName.Local != "QDocRoot" {
		return errors.New("unexpected QTS XML root")
	}
	return nil
}
func (c *Collector) logout(sid string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	q := url.Values{"sid": {sid}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(c.config.BaseURL, "/")+"/cgi-bin/authLogout.cgi?"+q.Encode(), nil)
	if err == nil {
		resp, err := c.client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
		}
	}
}
func parseFloat(v string) float64 { n, _ := strconv.ParseFloat(strings.TrimSpace(v), 64); return n }
func parseInt(v string) int       { n, _ := strconv.Atoi(strings.TrimSpace(v)); return n }
func formatUptime(d, h, m, s string) string {
	parts := []string{}
	for _, p := range []struct{ v, suffix string }{{d, "d"}, {h, "h"}, {m, "m"}, {s, "s"}} {
		n, e := strconv.Atoi(p.v)
		if e == nil && n > 0 {
			parts = append(parts, fmt.Sprintf("%d%s", n, p.suffix))
		}
	}
	if len(parts) == 0 {
		return "unknown"
	}
	return strings.Join(parts, " ")
}
