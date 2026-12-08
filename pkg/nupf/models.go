// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

package nupf

import "time"

// The parts of TS 29.564 (Nupf_EventExposure, Rel-18 YAML TS29564_Nupf_EventExposure.yaml) and
// TS 29.571 that this UPF serves. Attribute names follow the YAML.

const (
	EventUserDataUsageMeasures = "USER_DATA_USAGE_MEASURES"

	TriggerOneTime  = "ONE_TIME"
	TriggerPeriodic = "PERIODIC"

	MeasurementVolume     = "VOLUME_MEASUREMENT"
	MeasurementThroughput = "THROUGHPUT_MEASUREMENT"

	GranularityPerSession = "PER_SESSION"

	OpReplace = "replace"
)

type Snssai struct {
	Sst int32  `json:"sst"`
	Sd  string `json:"sd,omitempty"`
}

type IPAddr struct {
	Ipv4Addr   string `json:"ipv4Addr,omitempty"`
	Ipv6Addr   string `json:"ipv6Addr,omitempty"`
	Ipv6Prefix string `json:"ipv6Prefix,omitempty"`
}

type CreateEventSubscription struct {
	Subscription      *UpfEventSubscription `json:"subscription"`
	SupportedFeatures string                `json:"supportedFeatures,omitempty"`
}

type CreatedEventSubscription struct {
	Subscription   UpfEventSubscription `json:"subscription"`
	SubscriptionID string               `json:"subscriptionId"`
	ReportList     []NotificationItem   `json:"reportList,omitempty"`
}

type UpfEventSubscription struct {
	EventList           []UpfEvent   `json:"eventList"`
	EventNotifyURI      string       `json:"eventNotifyUri"`
	NotifyCorrelationID string       `json:"notifyCorrelationId"`
	EventReportingMode  UpfEventMode `json:"eventReportingMode"`
	NfID                string       `json:"nfId"`
	UeIPAddress         *IPAddr      `json:"ueIpAddress,omitempty"`
	AnyUe               bool         `json:"anyUe,omitempty"`
	Supi                string       `json:"supi,omitempty"`
	Dnn                 string       `json:"dnn,omitempty"`
	Snssai              *Snssai      `json:"snssai,omitempty"`
}

type UpfEventMode struct {
	Trigger    string     `json:"trigger"`
	MaxReports int        `json:"maxReports,omitempty"`
	Expiry     *time.Time `json:"expiry,omitempty"`
	RepPeriod  int        `json:"repPeriod,omitempty"`
	SampRatio  int        `json:"sampRatio,omitempty"`
}

type UpfEvent struct {
	Type                     string   `json:"type"`
	ImmediateFlag            bool     `json:"immediateFlag,omitempty"`
	MeasurementTypes         []string `json:"measurementTypes,omitempty"`
	AppIDs                   []string `json:"appIds,omitempty"`
	TrafficFilters           []any    `json:"trafficFilters,omitempty"`
	GranularityOfMeasurement string   `json:"granularityOfMeasurement,omitempty"`
}

type NotificationData struct {
	NotificationItems []NotificationItem `json:"notificationItems"`
	CorrelationID     string             `json:"correlationId,omitempty"`
}

type NotificationItem struct {
	EventType                 string                      `json:"eventType"`
	UeIpv4Addr                string                      `json:"ueIpv4Addr,omitempty"`
	Dnn                       string                      `json:"dnn,omitempty"`
	Snssai                    *Snssai                     `json:"snssai,omitempty"`
	TimeStamp                 time.Time                   `json:"timeStamp"`
	StartTime                 *time.Time                  `json:"startTime,omitempty"`
	UserDataUsageMeasurements []UserDataUsageMeasurements `json:"userDataUsageMeasurements,omitempty"`
}

type UserDataUsageMeasurements struct {
	VolumeMeasurement               *VolumeMeasurement               `json:"volumeMeasurement,omitempty"`
	ThroughputMeasurement           *ThroughputMeasurement           `json:"throughputMeasurement,omitempty"`
	ThroughputStatisticsMeasurement *ThroughputStatisticsMeasurement `json:"throughputStatisticsMeasurement,omitempty"`
}

// VolumeMeasurement: volumes are TS 29.571 TrafficVolume strings ("1234 B"), packet counts Uint64.
type VolumeMeasurement struct {
	TotalVolume      string `json:"totalVolume"`
	UlVolume         string `json:"ulVolume"`
	DlVolume         string `json:"dlVolume"`
	TotalNbOfPackets uint64 `json:"totalNbOfPackets"`
	UlNbOfPackets    uint64 `json:"ulNbOfPackets"`
	DlNbOfPackets    uint64 `json:"dlNbOfPackets"`
}

// ThroughputMeasurement: TS 29.571 BitRate ("800 bps") and PacketRate ("2.5 pps") strings.
type ThroughputMeasurement struct {
	UlThroughput       string `json:"ulThroughput"`
	DlThroughput       string `json:"dlThroughput"`
	UlPacketThroughput string `json:"ulPacketThroughput"`
	DlPacketThroughput string `json:"dlPacketThroughput"`
}

// ThroughputStatisticsMeasurement: the period's average and peak bit and packet rates (BitRate
// and PacketRate strings). Attribute names are the YAML's, including "dlPeakThroughPut".
type ThroughputStatisticsMeasurement struct {
	UlAverageThroughput       string `json:"ulAverageThroughput"`
	DlAverageThroughput       string `json:"dlAverageThroughput"`
	UlPeakThroughput          string `json:"ulPeakThroughput"`
	DlPeakThroughput          string `json:"dlPeakThroughPut"`
	UlAveragePacketThroughput string `json:"ulAveragePacketThroughput"`
	DlAveragePacketThroughput string `json:"dlAveragePacketThroughput"`
	UlPeakPacketThroughput    string `json:"ulPeakPacketThroughput"`
	DlPeakPacketThroughput    string `json:"dlPeakPacketThroughput"`
}

type PatchItem struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

type InvalidParam struct {
	Param  string `json:"param"`
	Reason string `json:"reason,omitempty"`
}

type ProblemDetails struct {
	Title         string         `json:"title,omitempty"`
	Status        int            `json:"status"`
	Detail        string         `json:"detail,omitempty"`
	Cause         string         `json:"cause,omitempty"`
	InvalidParams []InvalidParam `json:"invalidParams,omitempty"`
}
