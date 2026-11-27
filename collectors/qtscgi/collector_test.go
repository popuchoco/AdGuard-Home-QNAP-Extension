package qtscgi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCollectReadOnlyQTSStatus(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/cgi-bin/authLogin.cgi":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			if r.Form.Get("user") != "monitor" || r.Form.Get("pwd") != "c2VjcmV0" {
				t.Errorf("unexpected authentication form")
			}
			_, _ = w.Write([]byte(`<QDocRoot><authPassed>1</authPassed><authSid>test-sid</authSid></QDocRoot>`))
		case "/cgi-bin/management/manaRequest.cgi":
			if r.URL.Query().Get("sid") != "test-sid" || r.URL.Query().Get("subfunc") != "sysinfo" {
				t.Errorf("unexpected system query: %v", r.URL.Query())
			}
			_, _ = w.Write([]byte(`<QDocRoot><authPassed>1</authPassed><model><modelName>TS-X41</modelName><displayModelName>TS-431K</displayModelName></model><firmware><version>5.2.0</version><number>3350</number></firmware><cpu_usage>12.5 %</cpu_usage><total_memory>1000.0</total_memory><free_memory>500.0</free_memory><uptime_day>1</uptime_day><uptime_hour>2</uptime_hour><uptime_min>3</uptime_min><sys_tempc>42</sys_tempc><disk_num>4</disk_num></QDocRoot>`))
		case "/cgi-bin/disk/disk_manage.cgi":
			_, _ = w.Write([]byte(`<QDocRoot><authPassed>1</authPassed><Volume_Index><row><vol_no>1</vol_no><vol_status>0</vol_status><vol_label>DataVol1</vol_label><volume_type>static</volume_type></row></Volume_Index></QDocRoot>`))
		case "/cgi-bin/disk/qsmart.cgi":
			_, _ = w.Write([]byte(`<QDocRoot><authPassed>1</authPassed><Disk_Info><entry><Disk_Alias>Disk 1</Disk_Alias><Health>Good</Health><Disk_Status>0</Disk_Status><Temperature><oC>39</oC><oF>102</oF></Temperature><LastTestSts>Complete</LastTestSts></entry></Disk_Info></QDocRoot>`))
		case "/cgi-bin/authLogout.cgi":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c, err := New(Config{BaseURL: server.URL, Username: "monitor", Password: "secret", Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	system, err := c.CollectSystem(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if system.Model != "TS-431K" || system.Firmware != "5.2.0" || system.TotalMemoryMB != 1000 || system.SystemTemperatureC != 42 || system.Uptime != "1d 2h 3m" {
		t.Fatalf("unexpected system snapshot: %+v", system)
	}
	storage, err := c.CollectStorage(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(storage.Volumes) != 1 || storage.Volumes[0].StatusCode != "0" || storage.Volumes[0].Label != "DataVol1" || len(storage.Disks) != 1 || storage.Disks[0].TemperatureC != "39" {
		t.Fatalf("unexpected storage snapshot: %+v", storage)
	}
}

func TestRejectsAuthenticationFailureWithoutReturningSID(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`<QDocRoot><authPassed>0</authPassed><errorValue>-1</errorValue></QDocRoot>`))
	}))
	defer server.Close()
	c, err := New(Config{BaseURL: server.URL, Username: "monitor", Password: "wrong"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = c.CollectSystem(context.Background())
	if err == nil || !strings.Contains(err.Error(), "authentication rejected") || strings.Contains(err.Error(), "wrong") {
		t.Fatalf("unexpected authentication error: %v", err)
	}
}
