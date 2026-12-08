// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Package nupf serves Nupf_EventExposure (TS 29.564) for the event USER_DATA_USAGE_MEASURES:
// per PDU session volume and throughput, reported periodically (or once) to the subscriber's
// eventNotifyUri. It serves any-UE subscriptions and subscriptions for one UE IPv4 address,
// at PER_SESSION granularity; application and flow granularity, traffic filters, SUPI targets
// and the other events are refused with 501.
//
// With Config.ThroughputStatistics, a THROUGHPUT_MEASUREMENT report also carries
// throughputStatisticsMeasurement: the period's average rates and the peak rates, the highest
// rate between two consecutive reads of the session's counters (Session.At) in the period.
package nupf

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/TOSSI-Foundation/tossi-upf/logger"
)

// Session is the usage of one PDU session counted by the UPF since it first saw the session.
type Session struct {
	ID                                     uint64 // the UPF's F-SEID
	UEIPv4                                 net.IP
	ULBytes, DLBytes, ULPackets, DLPackets uint64
	// At is when the counters were read (zero: unknown; then no peak is sampled).
	At time.Time
}

// Sessions returns the current sessions with their cumulative usage.
type Sessions func() []Session

// Config of the service.
type Config struct {
	// APIRoot of this UPF's SBI, for the Location of created subscriptions.
	APIRoot string
	// Snssai and Dnn are put into every report item when set: the UPF's slice and DNN when it
	// serves exactly one (PFCP gives the UPF no S-NSSAI per session).
	Snssai *Snssai
	Dnn    string
	// MaxExpiry caps (and, when none is requested, sets) a subscription's lifetime (24h).
	MaxExpiry time.Duration
	// MinRepPeriod is the shortest reporting period accepted, in seconds (10).
	MinRepPeriod int
	// ThroughputStatistics adds throughputStatisticsMeasurement (average and peak rates) to the
	// THROUGHPUT_MEASUREMENT reports.
	ThroughputStatistics bool
	// Client delivers the notifications.
	Client *http.Client
	Now    func() time.Time
}

const (
	basePath         = "/nupf-ee/v1/ee-subscriptions"
	defaultMaxExpiry = 24 * time.Hour
	defaultMinPeriod = 10
	notifyTimeout    = 5 * time.Second
)

// Service holds the subscriptions and sends their reports.
type Service struct {
	cfg      Config
	sessions Sessions

	mu   sync.Mutex
	subs map[string]*subscription
}

type subscription struct {
	id, uri    string
	req        UpfEventSubscription
	volume     bool
	throughput bool
	period     time.Duration
	next       time.Time
	expiry     time.Time
	maxReports int
	reports    int
	// last is the usage of each session at the previous report (or at the subscription),
	// lastAt its time: a report carries the usage since then.
	last   map[uint64]Session
	lastAt time.Time
	// peaks are the highest rates of each session since the previous report (statistics only).
	peaks map[uint64]*peak
}

// peak follows one session's rates between reads of its counters.
type peak struct {
	prev                       Session // the previous read
	ulBps, dlBps, ulPps, dlPps float64
	sampled                    bool
}

// observe takes a read of the session: the rates since the previous read raise the peaks.
func (p *peak) observe(se Session) {
	if se.At.IsZero() || !se.At.After(p.prev.At) {
		return
	}
	if !p.prev.At.IsZero() {
		secs := se.At.Sub(p.prev.At).Seconds()
		p.ulBps = max(p.ulBps, float64(delta(se.ULBytes, p.prev.ULBytes))*8/secs)
		p.dlBps = max(p.dlBps, float64(delta(se.DLBytes, p.prev.DLBytes))*8/secs)
		p.ulPps = max(p.ulPps, float64(delta(se.ULPackets, p.prev.ULPackets))/secs)
		p.dlPps = max(p.dlPps, float64(delta(se.DLPackets, p.prev.DLPackets))/secs)
		p.sampled = true
	}
	p.prev = se
}

// delta is the count between two reads; counters that restarted count from 0.
func delta(c, b uint64) uint64 {
	if c < b {
		return c
	}
	return c - b
}

// New returns the service; sessions is its usage source.
func New(cfg Config, sessions Sessions) *Service {
	if cfg.MaxExpiry <= 0 {
		cfg.MaxExpiry = defaultMaxExpiry
	}
	if cfg.MinRepPeriod <= 0 {
		cfg.MinRepPeriod = defaultMinPeriod
	}
	if cfg.Client == nil {
		cfg.Client = &http.Client{Timeout: notifyTimeout}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg, sessions: sessions, subs: map[string]*subscription{}}
}

// Register adds the Nupf_EventExposure resources to mux.
func (s *Service) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST "+basePath, s.create)
	mux.HandleFunc("PATCH "+basePath+"/{id}", s.modify)
	mux.HandleFunc("DELETE "+basePath+"/{id}", s.remove)
}

// Run sends the reports that are due, once a second, until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.tick(ctx)
		}
	}
}

// Subscriptions is the number of subscriptions held.
func (s *Service) Subscriptions() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.subs)
}

func (s *Service) create(w http.ResponseWriter, r *http.Request) {
	if !isMediaType(r, "application/json") {
		problem(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "the body must be application/json")
		return
	}
	var body CreateEventSubscription
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&body); err != nil || body.Subscription == nil {
		problem(w, http.StatusBadRequest, "INVALID_MSG_FORMAT", "the body is not a CreateEventSubscription")
		return
	}
	sub, status, p := s.accept(*body.Subscription)
	if p != nil {
		writeJSON(w, status, "application/problem+json", p)
		return
	}
	resp := CreatedEventSubscription{Subscription: sub.req, SubscriptionID: sub.uri}
	if slices.ContainsFunc(sub.req.EventList, func(e UpfEvent) bool { return e.ImmediateFlag }) {
		resp.ReportList = s.immediate(sub)
	}
	s.mu.Lock()
	s.subs[sub.id] = sub
	s.mu.Unlock()
	logger.PfcpLog.Infow("Nupf_EventExposure subscription created", "subscription", sub.id, "nf_instance", sub.req.NfID, "trigger", sub.req.EventReportingMode.Trigger, "period", sub.period, "until", sub.expiry.Format(time.RFC3339))
	w.Header().Set("Location", sub.uri)
	writeJSON(w, http.StatusCreated, "application/json", resp)
}

// accept validates a subscription and returns it with the values the UPF grants, or the
// status and problem that refuse it.
func (s *Service) accept(req UpfEventSubscription) (*subscription, int, *ProblemDetails) {
	var invalid []InvalidParam
	bad := func(param, reason string) { invalid = append(invalid, InvalidParam{Param: param, Reason: reason}) }
	if len(req.EventList) == 0 {
		bad("/subscription/eventList", "at least one event")
	}
	if u, err := url.Parse(req.EventNotifyURI); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		bad("/subscription/eventNotifyUri", "an http or https URI")
	}
	if req.NotifyCorrelationID == "" {
		bad("/subscription/notifyCorrelationId", "mandatory")
	}
	if req.NfID == "" {
		bad("/subscription/nfId", "mandatory")
	}
	mode := req.EventReportingMode
	if mode.Trigger != TriggerPeriodic && mode.Trigger != TriggerOneTime {
		bad("/subscription/eventReportingMode/trigger", "PERIODIC or ONE_TIME")
	}
	if mode.Trigger == TriggerPeriodic && mode.RepPeriod < s.cfg.MinRepPeriod {
		bad("/subscription/eventReportingMode/repPeriod", fmt.Sprintf("at least %d s for PERIODIC", s.cfg.MinRepPeriod))
	}
	if mode.MaxReports < 0 {
		bad("/subscription/eventReportingMode/maxReports", "not negative")
	}
	if !req.AnyUe && (req.UeIPAddress == nil || net.ParseIP(req.UeIPAddress.Ipv4Addr).To4() == nil) && req.Supi == "" {
		bad("/subscription", "anyUe, or ueIpAddress with an ipv4Addr")
	}
	if len(invalid) > 0 {
		return nil, http.StatusBadRequest, &ProblemDetails{
			Status: http.StatusBadRequest, Cause: "MANDATORY_IE_INCORRECT",
			Detail: "the subscription is not valid", InvalidParams: invalid,
		}
	}
	sub := &subscription{last: map[uint64]Session{}, peaks: map[uint64]*peak{}}
	for i, e := range req.EventList {
		at := fmt.Sprintf("/subscription/eventList/%d", i)
		switch {
		case e.Type != EventUserDataUsageMeasures:
			return nil, http.StatusNotImplemented, unsupported(at+"/type", "only USER_DATA_USAGE_MEASURES")
		case len(e.AppIDs) > 0 || len(e.TrafficFilters) > 0:
			return nil, http.StatusNotImplemented, unsupported(at, "appIds and trafficFilters are not supported")
		case e.GranularityOfMeasurement != "" && e.GranularityOfMeasurement != GranularityPerSession:
			return nil, http.StatusNotImplemented, unsupported(at+"/granularityOfMeasurement", "only PER_SESSION")
		}
		if len(e.MeasurementTypes) == 0 {
			sub.volume, sub.throughput = true, true
		}
		for _, m := range e.MeasurementTypes {
			switch m {
			case MeasurementVolume:
				sub.volume = true
			case MeasurementThroughput:
				sub.throughput = true
			default:
				return nil, http.StatusNotImplemented, unsupported(at+"/measurementTypes", "only VOLUME_MEASUREMENT and THROUGHPUT_MEASUREMENT")
			}
		}
	}
	if req.Supi != "" {
		return nil, http.StatusNotImplemented, unsupported("/subscription/supi", "the UPF does not know SUPIs; use anyUe or ueIpAddress")
	}
	now := s.cfg.Now()
	sub.expiry = now.Add(s.cfg.MaxExpiry)
	if mode.Expiry != nil {
		if !mode.Expiry.After(now) {
			return nil, http.StatusBadRequest, &ProblemDetails{
				Status: http.StatusBadRequest, Cause: "MANDATORY_IE_INCORRECT",
				InvalidParams: []InvalidParam{{Param: "/subscription/eventReportingMode/expiry", Reason: "in the past"}},
			}
		}
		if mode.Expiry.Before(sub.expiry) {
			sub.expiry = *mode.Expiry
		}
	}
	granted := sub.expiry.UTC()
	req.EventReportingMode.Expiry = &granted
	sub.maxReports = mode.MaxReports
	period := mode.RepPeriod
	if mode.Trigger == TriggerOneTime {
		sub.maxReports = 1
		if period < s.cfg.MinRepPeriod {
			period = s.cfg.MinRepPeriod
		}
	}
	sub.period = time.Duration(period) * time.Second
	sub.id = newID()
	sub.uri = strings.TrimRight(s.cfg.APIRoot, "/") + basePath + "/" + sub.id
	sub.req = req
	sub.next, sub.lastAt = now.Add(sub.period), now
	for _, se := range s.sessions() {
		if s.matches(sub, se) {
			sub.last[se.ID] = se
			sub.peaks[se.ID] = &peak{prev: se}
		}
	}
	return sub, 0, nil
}

func unsupported(param, reason string) *ProblemDetails {
	return &ProblemDetails{
		Status: http.StatusNotImplemented, Cause: "UNSUPPORTED_EVENT_SUBSCRIPTION",
		Detail: reason, InvalidParams: []InvalidParam{{Param: param, Reason: reason}},
	}
}

func (s *Service) modify(w http.ResponseWriter, r *http.Request) {
	if !isMediaType(r, "application/json-patch+json") {
		problem(w, http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "the body must be application/json-patch+json")
		return
	}
	var patch []PatchItem
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&patch); err != nil || len(patch) == 0 {
		problem(w, http.StatusBadRequest, "INVALID_MSG_FORMAT", "the body is not a JSON Patch")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sub, ok := s.subs[r.PathValue("id")]
	if !ok {
		problem(w, http.StatusNotFound, "SUBSCRIPTION_NOT_FOUND", "no such subscription")
		return
	}
	now := s.cfg.Now()
	expiry, period := sub.expiry, sub.period
	for _, p := range patch {
		if p.Op != OpReplace && p.Op != "add" {
			problem(w, http.StatusBadRequest, "INVALID_MSG_FORMAT", "only replace and add are supported")
			return
		}
		switch p.Path {
		case "/eventReportingMode/expiry":
			v, _ := p.Value.(string)
			t, err := time.Parse(time.RFC3339, v)
			if err != nil || !t.After(now) {
				problem(w, http.StatusBadRequest, "MANDATORY_IE_INCORRECT", "expiry must be a future RFC 3339 time")
				return
			}
			expiry = t
			if limit := now.Add(s.cfg.MaxExpiry); t.After(limit) {
				expiry = limit
			}
		case "/eventReportingMode/repPeriod":
			v, ok := p.Value.(float64)
			if !ok || int(v) < s.cfg.MinRepPeriod {
				problem(w, http.StatusBadRequest, "MANDATORY_IE_INCORRECT", fmt.Sprintf("repPeriod must be at least %d s", s.cfg.MinRepPeriod))
				return
			}
			period = time.Duration(int(v)) * time.Second
		default:
			problem(w, http.StatusBadRequest, "MANDATORY_IE_INCORRECT", "only /eventReportingMode/expiry and /eventReportingMode/repPeriod can be modified")
			return
		}
	}
	sub.expiry, sub.period = expiry, period
	granted := expiry.UTC()
	sub.req.EventReportingMode.Expiry = &granted
	sub.req.EventReportingMode.RepPeriod = int(period / time.Second)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) remove(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	_, ok := s.subs[r.PathValue("id")]
	delete(s.subs, r.PathValue("id"))
	s.mu.Unlock()
	if !ok {
		problem(w, http.StatusNotFound, "SUBSCRIPTION_NOT_FOUND", "no such subscription")
		return
	}
	logger.PfcpLog.Infow("Nupf_EventExposure subscription deleted", "subscription", r.PathValue("id"))
	w.WriteHeader(http.StatusNoContent)
}

// matches says whether a session is in a subscription's target.
func (s *Service) matches(sub *subscription, se Session) bool {
	r := sub.req
	if r.Dnn != "" && r.Dnn != s.cfg.Dnn {
		return false
	}
	if r.Snssai != nil && (s.cfg.Snssai == nil || *r.Snssai != *s.cfg.Snssai) {
		return false
	}
	if !r.AnyUe {
		return se.UEIPv4 != nil && r.UeIPAddress != nil && se.UEIPv4.Equal(net.ParseIP(r.UeIPAddress.Ipv4Addr))
	}
	return true
}

// immediate is the report list of a created subscription: each session's usage since the UPF
// first saw it (no throughput: there is no period).
func (s *Service) immediate(sub *subscription) []NotificationItem {
	now := s.cfg.Now()
	var items []NotificationItem
	for _, se := range s.sessions() {
		if s.matches(sub, se) {
			items = append(items, s.item(sub, se, Session{}, now, nil, 0, nil))
		}
	}
	return items
}

// item is the report of one session: the usage between base and cur, over secs seconds
// (throughput only when secs > 0); pk holds the peak rates of the period (statistics).
func (s *Service) item(sub *subscription, cur, base Session, now time.Time, start *time.Time, secs float64, pk *peak) NotificationItem {
	ulB, dlB, ulP, dlP := delta(cur.ULBytes, base.ULBytes), delta(cur.DLBytes, base.DLBytes), delta(cur.ULPackets, base.ULPackets), delta(cur.DLPackets, base.DLPackets)
	m := UserDataUsageMeasurements{}
	if sub.volume {
		m.VolumeMeasurement = &VolumeMeasurement{
			TotalVolume: volume(ulB + dlB), UlVolume: volume(ulB), DlVolume: volume(dlB),
			TotalNbOfPackets: ulP + dlP, UlNbOfPackets: ulP, DlNbOfPackets: dlP,
		}
	}
	if sub.throughput && secs > 0 {
		m.ThroughputMeasurement = &ThroughputMeasurement{
			UlThroughput: bitRate(float64(ulB) * 8 / secs), DlThroughput: bitRate(float64(dlB) * 8 / secs),
			UlPacketThroughput: packetRate(float64(ulP) / secs), DlPacketThroughput: packetRate(float64(dlP) / secs),
		}
		if s.cfg.ThroughputStatistics {
			m.ThroughputStatisticsMeasurement = statistics(float64(ulB)*8/secs, float64(dlB)*8/secs,
				float64(ulP)/secs, float64(dlP)/secs, pk)
		}
	}
	it := NotificationItem{EventType: EventUserDataUsageMeasures, Dnn: s.cfg.Dnn, Snssai: s.cfg.Snssai, TimeStamp: now.UTC(), StartTime: start}
	if cur.UEIPv4 != nil {
		it.UeIpv4Addr = cur.UEIPv4.String()
	}
	if m.VolumeMeasurement != nil || m.ThroughputMeasurement != nil || m.ThroughputStatisticsMeasurement != nil {
		it.UserDataUsageMeasurements = []UserDataUsageMeasurements{m}
	}
	return it
}

// statistics is the period's averages and peaks. A peak is never below the average: with no
// read inside the period (or rates sampled over intervals that straddle its ends) the average
// is the best bound known.
func statistics(ulBps, dlBps, ulPps, dlPps float64, pk *peak) *ThroughputStatisticsMeasurement {
	pu, pd, ppu, ppd := ulBps, dlBps, ulPps, dlPps
	if pk != nil && pk.sampled {
		pu, pd, ppu, ppd = max(pu, pk.ulBps), max(pd, pk.dlBps), max(ppu, pk.ulPps), max(ppd, pk.dlPps)
	}
	return &ThroughputStatisticsMeasurement{
		UlAverageThroughput: bitRate(ulBps), DlAverageThroughput: bitRate(dlBps),
		UlPeakThroughput: bitRate(pu), DlPeakThroughput: bitRate(pd),
		UlAveragePacketThroughput: packetRate(ulPps), DlAveragePacketThroughput: packetRate(dlPps),
		UlPeakPacketThroughput: packetRate(ppu), DlPeakPacketThroughput: packetRate(ppd),
	}
}

type delivery struct {
	sub  *subscription
	data NotificationData
	last bool // the subscription ends with this report
}

// tick sends the reports that are due and ends the subscriptions that expired.
func (s *Service) tick(ctx context.Context) {
	now := s.cfg.Now()
	current := s.sessions()
	var out []delivery
	s.mu.Lock()
	for id, sub := range s.subs {
		if !now.Before(sub.expiry) {
			logger.PfcpLog.Infow("Nupf_EventExposure subscription expired", "subscription", id)
			delete(s.subs, id)
			continue
		}
		if s.cfg.ThroughputStatistics && sub.throughput {
			s.sample(sub, current)
		}
		if now.Before(sub.next) {
			continue
		}
		start := sub.lastAt.UTC()
		secs := now.Sub(sub.lastAt).Seconds()
		next := map[uint64]Session{}
		peaks := map[uint64]*peak{}
		var items []NotificationItem
		for _, se := range current {
			if !s.matches(sub, se) {
				continue
			}
			items = append(items, s.item(sub, se, sub.last[se.ID], now, &start, secs, sub.peaks[se.ID]))
			next[se.ID] = se
			peaks[se.ID] = &peak{prev: se} // the next period's peaks start from this read
		}
		sub.last, sub.lastAt, sub.next, sub.peaks = next, now, now.Add(sub.period), peaks
		sub.reports++
		final := sub.maxReports > 0 && sub.reports >= sub.maxReports
		if final {
			delete(s.subs, id)
		}
		if len(items) > 0 {
			out = append(out, delivery{sub: sub, data: NotificationData{NotificationItems: items, CorrelationID: sub.req.NotifyCorrelationID}, last: final})
		}
	}
	s.mu.Unlock()
	for _, d := range out {
		s.notify(ctx, d)
	}
}

// sample folds the current reads into the subscription's peaks (s.mu held).
func (s *Service) sample(sub *subscription, current []Session) {
	for _, se := range current {
		if !s.matches(sub, se) {
			continue
		}
		p, ok := sub.peaks[se.ID]
		if !ok {
			p = &peak{prev: sub.last[se.ID]}
			if p.prev.At.IsZero() { // a session new in this period: its first read starts the rates
				p.prev = se
			}
			sub.peaks[se.ID] = p
		}
		p.observe(se)
	}
}

// notify posts one report. A subscriber that answers 404 no longer wants the subscription.
func (s *Service) notify(ctx context.Context, d delivery) {
	body, err := json.Marshal(d.data)
	if err != nil {
		logger.PfcpLog.Errorw("Nupf_EventExposure notification could not be made", "error", err)
		return
	}
	nctx, cancel := context.WithTimeout(ctx, notifyTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(nctx, http.MethodPost, d.sub.req.EventNotifyURI, bytes.NewReader(body))
	if err != nil {
		logger.PfcpLog.Errorw("Nupf_EventExposure notification not sent", "uri", d.sub.req.EventNotifyURI, "error", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.cfg.Client.Do(req)
	if err != nil {
		logger.PfcpLog.Warnw("Nupf_EventExposure notification failed", "subscription", d.sub.id, "error", err)
		return
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		logger.PfcpLog.Debugw("Nupf_EventExposure notification answer", "error", err)
	}
	switch {
	case resp.StatusCode == http.StatusNotFound && !d.last:
		logger.PfcpLog.Infow("Nupf_EventExposure subscriber answered 404: subscription ended", "subscription", d.sub.id)
		s.mu.Lock()
		delete(s.subs, d.sub.id)
		s.mu.Unlock()
	case resp.StatusCode >= 300:
		logger.PfcpLog.Warnw("Nupf_EventExposure notification refused", "subscription", d.sub.id, "status", resp.StatusCode)
	}
}

func volume(b uint64) string        { return fmt.Sprintf("%d B", b) }
func bitRate(bps float64) string    { return fmt.Sprintf("%.3f Kbps", bps/1000) }
func packetRate(pps float64) string { return fmt.Sprintf("%.3f pps", pps) }

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b[:])
}

func isMediaType(r *http.Request, want string) bool {
	t, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && t == want
}

func problem(w http.ResponseWriter, status int, cause, detail string) {
	writeJSON(w, status, "application/problem+json", ProblemDetails{Status: status, Cause: cause, Detail: detail})
}

func writeJSON(w http.ResponseWriter, status int, contentType string, v any) {
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		logger.PfcpLog.Warnw("Nupf_EventExposure answer could not be written", "error", err)
	}
}
