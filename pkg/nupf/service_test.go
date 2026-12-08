// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nupf

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	ue1        = "192.168.100.1"
	ue2        = "192.168.100.2"
	testCorrID = "corr-1"
	testNfID   = "6a1b2c3d-0000-4000-8000-0000000000a1"
)

var (
	t0    = time.Date(2026, 10, 31, 12, 0, 0, 0, time.UTC)
	slice = &Snssai{Sst: 1, Sd: "010203"}
)

type harness struct {
	t      *testing.T
	svc    *Service
	srv    *httptest.Server
	sink   *httptest.Server
	mu     sync.Mutex
	now    time.Time
	sess   []Session
	notes  []NotificationData
	answer int // the subscriber's status (204 by default)
}

func newHarness(t *testing.T) *harness {
	h := &harness{t: t, now: t0, answer: http.StatusNoContent}
	h.sink = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var n NotificationData
		if err := json.NewDecoder(r.Body).Decode(&n); err != nil {
			t.Errorf("notification is not NotificationData: %v", err)
		}
		h.mu.Lock()
		h.notes = append(h.notes, n)
		status := h.answer
		h.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(h.sink.Close)
	h.svc = New(Config{
		APIRoot: "http://upf:8080", Snssai: slice, Dnn: "internet",
		Now: func() time.Time { h.mu.Lock(); defer h.mu.Unlock(); return h.now },
	}, func() []Session { h.mu.Lock(); defer h.mu.Unlock(); return append([]Session(nil), h.sess...) })
	mux := http.NewServeMux()
	h.svc.Register(mux)
	h.srv = httptest.NewServer(mux)
	t.Cleanup(h.srv.Close)
	return h
}

func (h *harness) set(s ...Session) { h.mu.Lock(); h.sess = s; h.mu.Unlock() }

// step moves the clock and runs the reporter once.
func (h *harness) step(d time.Duration) {
	h.mu.Lock()
	h.now = h.now.Add(d)
	h.mu.Unlock()
	h.svc.tick(context.Background())
}

func (h *harness) notifications() []NotificationData {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]NotificationData(nil), h.notes...)
}

func (h *harness) request(method, path, contentType string, body any) (int, []byte) {
	h.t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(context.Background(), method, h.srv.URL+path, r)
	if err != nil {
		h.t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		h.t.Fatal(err)
	}
	return resp.StatusCode, b
}

func (h *harness) subscribe(edit func(*UpfEventSubscription)) (int, CreatedEventSubscription, []byte) {
	h.t.Helper()
	s := UpfEventSubscription{
		EventList:           []UpfEvent{{Type: EventUserDataUsageMeasures, GranularityOfMeasurement: GranularityPerSession}},
		EventNotifyURI:      h.sink.URL + "/nnwdaf-callback/v1/upf-events/" + testCorrID,
		NotifyCorrelationID: testCorrID,
		EventReportingMode:  UpfEventMode{Trigger: TriggerPeriodic, RepPeriod: 10},
		NfID:                testNfID,
		AnyUe:               true,
	}
	if edit != nil {
		edit(&s)
	}
	status, b := h.request(http.MethodPost, basePath, "application/json", CreateEventSubscription{Subscription: &s})
	var c CreatedEventSubscription
	if status == http.StatusCreated {
		if err := json.Unmarshal(b, &c); err != nil {
			h.t.Fatal(err)
		}
	}
	return status, c, b
}

func session(id uint64, ip string, ulB, dlB, ulP, dlP uint64) Session {
	return Session{ID: id, UEIPv4: net.ParseIP(ip), ULBytes: ulB, DLBytes: dlB, ULPackets: ulP, DLPackets: dlP}
}

func TestPeriodicUsageReports(t *testing.T) {
	h := newHarness(t)
	h.set(session(1, ue1, 1000, 5000, 10, 50))
	status, created, _ := h.subscribe(nil)
	if status != http.StatusCreated || !strings.HasPrefix(created.SubscriptionID, "http://upf:8080"+basePath+"/") {
		t.Fatalf("create: %d, subscriptionId %q", status, created.SubscriptionID)
	}
	if e := created.Subscription.EventReportingMode.Expiry; e == nil || !e.Equal(t0.Add(24*time.Hour)) {
		t.Errorf("granted expiry %v, want the 24 h maximum", e)
	}

	h.step(5 * time.Second) // not due
	if n := len(h.notifications()); n != 0 {
		t.Fatalf("%d notifications before the period", n)
	}
	h.set(session(1, ue1, 1000+10_000, 5000+40_000, 10+10, 50+40), session(2, ue2, 2_000, 0, 2, 0))
	h.step(5 * time.Second) // 10 s after the subscription
	notes := h.notifications()
	if len(notes) != 1 || notes[0].CorrelationID != testCorrID || len(notes[0].NotificationItems) != 2 {
		t.Fatalf("notifications %+v, want one with two items", notes)
	}
	items := map[string]NotificationItem{}
	for _, it := range notes[0].NotificationItems {
		items[it.UeIpv4Addr] = it
	}
	got := items[ue1]
	if got.EventType != EventUserDataUsageMeasures || got.Dnn != "internet" || got.Snssai == nil || *got.Snssai != *slice ||
		got.StartTime == nil || !got.StartTime.Equal(t0) || !got.TimeStamp.Equal(t0.Add(10*time.Second)) {
		t.Errorf("item %+v", got)
	}
	m := got.UserDataUsageMeasurements[0]
	wantVol := VolumeMeasurement{TotalVolume: "50000 B", UlVolume: "10000 B", DlVolume: "40000 B", TotalNbOfPackets: 50, UlNbOfPackets: 10, DlNbOfPackets: 40}
	if *m.VolumeMeasurement != wantVol {
		t.Errorf("volume %+v, want the usage since the subscription %+v", *m.VolumeMeasurement, wantVol)
	}
	wantTp := ThroughputMeasurement{UlThroughput: "8.000 Kbps", DlThroughput: "32.000 Kbps", UlPacketThroughput: "1.000 pps", DlPacketThroughput: "4.000 pps"}
	if *m.ThroughputMeasurement != wantTp {
		t.Errorf("throughput %+v, want %+v", *m.ThroughputMeasurement, wantTp)
	}
	if v := items[ue2].UserDataUsageMeasurements[0].VolumeMeasurement; v.UlVolume != "2000 B" {
		t.Errorf("new session: %+v, want its usage since it started", v)
	}

	// The next period carries only its own usage; a restarted counter counts in full.
	h.set(session(1, ue1, 11_000+500, 45_000, 21, 90), session(2, ue2, 300, 0, 1, 0))
	h.step(10 * time.Second)
	notes = h.notifications()
	for _, it := range notes[1].NotificationItems {
		v := it.UserDataUsageMeasurements[0].VolumeMeasurement
		switch it.UeIpv4Addr {
		case ue1:
			if v.UlVolume != "500 B" || v.DlVolume != "0 B" || v.UlNbOfPackets != 1 {
				t.Errorf("second period %s: %+v", ue1, v)
			}
		case ue2:
			if v.UlVolume != "300 B" {
				t.Errorf("restarted counter %s: %+v, want 300 B", ue2, v)
			}
		}
	}
}

func TestImmediateReportAndMeasurementTypes(t *testing.T) {
	h := newHarness(t)
	h.set(session(1, ue1, 1000, 2000, 1, 2))
	status, created, _ := h.subscribe(func(s *UpfEventSubscription) {
		s.EventList[0].ImmediateFlag = true
		s.EventList[0].MeasurementTypes = []string{MeasurementVolume}
	})
	if status != http.StatusCreated || len(created.ReportList) != 1 {
		t.Fatalf("create %d, reportList %+v", status, created.ReportList)
	}
	m := created.ReportList[0].UserDataUsageMeasurements[0]
	if m.VolumeMeasurement.TotalVolume != "3000 B" || m.ThroughputMeasurement != nil {
		t.Errorf("immediate report %+v, want the volume since the session started and no throughput", m)
	}
	h.set(session(1, ue1, 2000, 2000, 2, 2))
	h.step(10 * time.Second)
	if m := h.notifications()[0].NotificationItems[0].UserDataUsageMeasurements[0]; m.ThroughputMeasurement != nil {
		t.Errorf("throughput reported for VOLUME_MEASUREMENT only: %+v", m)
	}
}

func TestTargetFilters(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(*UpfEventSubscription)
		want []string
	}{
		{"one UE", func(s *UpfEventSubscription) { s.AnyUe = false; s.UeIPAddress = &IPAddr{Ipv4Addr: ue2} }, []string{ue2}},
		{"the UPF's slice", func(s *UpfEventSubscription) { s.Snssai = &Snssai{Sst: 1, Sd: "010203"} }, []string{ue1, ue2}},
		{"another slice", func(s *UpfEventSubscription) { s.Snssai = &Snssai{Sst: 2} }, nil},
		{"another DNN", func(s *UpfEventSubscription) { s.Dnn = "ims" }, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			h.set(session(1, ue1, 1, 1, 1, 1), session(2, ue2, 1, 1, 1, 1))
			if status, _, b := h.subscribe(c.edit); status != http.StatusCreated {
				t.Fatalf("create %d %s", status, b)
			}
			h.set(session(1, ue1, 9, 9, 9, 9), session(2, ue2, 9, 9, 9, 9))
			h.step(10 * time.Second)
			var got []string
			for _, n := range h.notifications() {
				for _, it := range n.NotificationItems {
					got = append(got, it.UeIpv4Addr)
				}
			}
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Errorf("reported %v, want %v", got, c.want)
			}
		})
	}
}

func TestRefusals(t *testing.T) {
	for _, c := range []struct {
		name   string
		edit   func(*UpfEventSubscription)
		status int
		param  string
	}{
		{"no correlation ID", func(s *UpfEventSubscription) { s.NotifyCorrelationID = "" }, 400, "/subscription/notifyCorrelationId"},
		{"short period", func(s *UpfEventSubscription) { s.EventReportingMode.RepPeriod = 5 }, 400, "/subscription/eventReportingMode/repPeriod"},
		{"no target", func(s *UpfEventSubscription) { s.AnyUe = false }, 400, "/subscription"},
		{"expiry in the past", func(s *UpfEventSubscription) { past := t0.Add(-time.Hour); s.EventReportingMode.Expiry = &past }, 400, "/subscription/eventReportingMode/expiry"},
		{"QoS monitoring", func(s *UpfEventSubscription) { s.EventList[0].Type = "QOS_MONITORING" }, 501, "/subscription/eventList/0/type"},
		{"per application", func(s *UpfEventSubscription) { s.EventList[0].GranularityOfMeasurement = "PER_APPLICATION" }, 501, "/subscription/eventList/0/granularityOfMeasurement"},
		{"application IDs", func(s *UpfEventSubscription) { s.EventList[0].AppIDs = []string{"app"} }, 501, "/subscription/eventList/0"},
		{"SUPI", func(s *UpfEventSubscription) { s.AnyUe = false; s.Supi = "imsi-001010000000001" }, 501, "/subscription/supi"},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t)
			status, _, b := h.subscribe(c.edit)
			var p ProblemDetails
			if err := json.Unmarshal(b, &p); err != nil {
				t.Fatalf("%d %s: %v", status, b, err)
			}
			if status != c.status || len(p.InvalidParams) == 0 || p.InvalidParams[0].Param != c.param {
				t.Errorf("answered %d %+v, want %d naming %s", status, p, c.status, c.param)
			}
			if h.svc.Subscriptions() != 0 {
				t.Error("a refused subscription was kept")
			}
		})
	}
	h := newHarness(t)
	if status, _ := h.request(http.MethodPost, basePath, "text/plain", map[string]any{}); status != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain answered %d, want 415", status)
	}
}

func TestModifyAndDelete(t *testing.T) {
	h := newHarness(t)
	_, created, _ := h.subscribe(nil)
	path := strings.TrimPrefix(created.SubscriptionID, "http://upf:8080")
	renew := t0.Add(2 * time.Hour).Format(time.RFC3339)
	if status, b := h.request(http.MethodPatch, path, "application/json-patch+json",
		[]PatchItem{{Op: OpReplace, Path: "/eventReportingMode/expiry", Value: renew}}); status != http.StatusNoContent {
		t.Fatalf("renewal answered %d %s", status, b)
	}
	if status, _ := h.request(http.MethodPatch, path, "application/json-patch+json",
		[]PatchItem{{Op: OpReplace, Path: "/eventList", Value: "x"}}); status != http.StatusBadRequest {
		t.Errorf("patch of eventList answered %d, want 400", status)
	}
	h.step(2*time.Hour + time.Second) // past the renewed expiry
	if h.svc.Subscriptions() != 0 {
		t.Error("expired subscription kept")
	}
	_, created, _ = h.subscribe(nil)
	path = strings.TrimPrefix(created.SubscriptionID, "http://upf:8080")
	if status, _ := h.request(http.MethodDelete, path, "", nil); status != http.StatusNoContent {
		t.Errorf("delete answered %d", status)
	}
	for _, m := range []string{http.MethodDelete, http.MethodPatch} {
		if status, _ := h.request(m, path, "application/json-patch+json", []PatchItem{{Op: OpReplace, Path: "/eventReportingMode/repPeriod", Value: 20}}); status != http.StatusNotFound {
			t.Errorf("%s of a deleted subscription answered %d, want 404", m, status)
		}
	}
}

func TestSubscriptionEnds(t *testing.T) {
	h := newHarness(t)
	h.set(session(1, ue1, 1, 1, 1, 1))
	if status, _, b := h.subscribe(func(s *UpfEventSubscription) { s.EventReportingMode = UpfEventMode{Trigger: TriggerOneTime} }); status != http.StatusCreated {
		t.Fatalf("ONE_TIME %d %s", status, b)
	}
	h.step(10 * time.Second)
	if h.svc.Subscriptions() != 0 || len(h.notifications()) != 1 {
		t.Errorf("ONE_TIME: %d subscriptions, %d reports; want 0 and 1", h.svc.Subscriptions(), len(h.notifications()))
	}

	h.answer = http.StatusNotFound // the subscriber forgot it
	h.subscribe(nil)
	h.step(10 * time.Second)
	if h.svc.Subscriptions() != 0 {
		t.Error("subscription kept after the subscriber answered 404")
	}
}

// read is session 1 (ue1) read at t0+secs.
func read(secs int, ulB, dlB, ulP, dlP uint64) Session {
	s := session(1, ue1, ulB, dlB, ulP, dlP)
	s.At = t0.Add(time.Duration(secs) * time.Second)
	return s
}

// TestThroughputStatistics: with ThroughputStatistics, a THROUGHPUT_MEASUREMENT report carries
// the period's average rates and the highest rate between two reads (never below the average);
// the attribute names are the YAML's (dlPeakThroughPut); without it, the reports are unchanged.
func TestThroughputStatistics(t *testing.T) {
	h := newHarness(t)
	h.svc.cfg.ThroughputStatistics = true
	h.set(read(0, 0, 0, 0, 0))
	if status, _, _ := h.subscribe(func(s *UpfEventSubscription) {
		s.EventList[0].MeasurementTypes = []string{MeasurementThroughput}
	}); status != http.StatusCreated {
		t.Fatalf("create %d", status)
	}
	// Reads every 5 s: 5000 B up in the first (8 kbit/s), 20000 B in the second (32 kbit/s).
	h.set(read(5, 5_000, 1_000, 5, 1))
	h.step(5 * time.Second)
	h.set(read(10, 25_000, 2_000, 30, 2))
	h.step(5 * time.Second)
	notes := h.notifications()
	if len(notes) != 1 {
		t.Fatalf("%d notifications", len(notes))
	}
	m := notes[0].NotificationItems[0].UserDataUsageMeasurements[0]
	want := ThroughputStatisticsMeasurement{
		UlAverageThroughput: "20.000 Kbps", DlAverageThroughput: "1.600 Kbps",
		UlPeakThroughput: "32.000 Kbps", DlPeakThroughput: "1.600 Kbps",
		UlAveragePacketThroughput: "3.000 pps", DlAveragePacketThroughput: "0.200 pps",
		UlPeakPacketThroughput: "5.000 pps", DlPeakPacketThroughput: "0.200 pps",
	}
	if m.ThroughputStatisticsMeasurement == nil || *m.ThroughputStatisticsMeasurement != want {
		t.Fatalf("statistics %+v, want %+v", m.ThroughputStatisticsMeasurement, want)
	}
	if m.ThroughputMeasurement == nil || m.ThroughputMeasurement.UlThroughput != "20.000 Kbps" || m.VolumeMeasurement != nil {
		t.Errorf("measurements %+v", m)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"dlPeakThroughPut":"1.600 Kbps"`, `"ulPeakThroughput":"32.000 Kbps"`, `"ulAveragePacketThroughput"`} {
		if !bytes.Contains(raw, []byte(k)) {
			t.Errorf("%s not in %s", k, raw)
		}
	}
	// The next period's peak covers only its own reads: an idle period peaks at 0.
	h.set(read(15, 25_000, 2_000, 30, 2))
	h.step(5 * time.Second)
	h.set(read(20, 25_000, 2_000, 30, 2))
	h.step(5 * time.Second)
	if s := h.notifications()[1].NotificationItems[0].UserDataUsageMeasurements[0].ThroughputStatisticsMeasurement; s == nil || s.UlPeakThroughput != "0.000 Kbps" {
		t.Errorf("idle period statistics %+v", s)
	}

	// Off (the default): no statistics.
	h2 := newHarness(t)
	h2.set(read(0, 0, 0, 0, 0))
	h2.subscribe(nil)
	h2.set(read(10, 1_000, 0, 1, 0))
	h2.step(10 * time.Second)
	if m := h2.notifications()[0].NotificationItems[0].UserDataUsageMeasurements[0]; m.ThroughputStatisticsMeasurement != nil {
		t.Errorf("statistics reported while disabled: %+v", m.ThroughputStatisticsMeasurement)
	}
}
