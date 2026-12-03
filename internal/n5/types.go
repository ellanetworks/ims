package n5

import (
	"encoding/json"
	"net/netip"
	"strconv"
)

// TS 29.514 clause 5.6.2.2
type AppSessionContext struct {
	AscReqData  *AppSessionContextReqData  `json:"ascReqData,omitempty"`
	AscRespData *AppSessionContextRespData `json:"ascRespData,omitempty"`
	EvsNotif    *EventsNotification        `json:"evsNotif,omitempty"`
}

// TS 29.514 clause 5.6.2.3
type AppSessionContextReqData struct {
	AFAppID       string                    `json:"afAppId,omitempty"`
	AFChargID     string                    `json:"afChargId,omitempty"`
	AFReqData     AFRequestedData           `json:"afReqData,omitempty"`
	DNN           string                    `json:"dnn,omitempty"`
	EvSubsc       *EventsSubscReqData       `json:"evSubsc,omitempty"`
	MedComponents map[string]MediaComponent `json:"medComponents,omitempty"`
	NotifURI      string                    `json:"notifUri"`
	ServURN       string                    `json:"servUrn,omitempty"`
	SliceInfo     *Snssai                   `json:"sliceInfo,omitempty"`
	SUPI          string                    `json:"supi,omitempty"`
	GPSI          string                    `json:"gpsi,omitempty"`
	McpttID       string                    `json:"mcpttId,omitempty"`
	ResPrio       ReservPriority            `json:"resPrio,omitempty"`
	SuppFeat      SupportedFeatures         `json:"suppFeat"`
	UEIPv4        netip.Addr                `json:"ueIpv4,omitzero"`
	UEIPv6        netip.Addr                `json:"ueIpv6,omitzero"`
}

// TS 29.514 clause 5.6.2.4
type AppSessionContextRespData struct {
	UEIDs    []UEIdentityInfo  `json:"ueIds,omitempty"`
	SuppFeat SupportedFeatures `json:"suppFeat,omitempty"`
}

// TS 29.514 clause 5.6.3.18
type AFRequestedData string

const AFRequestedUEIdentity AFRequestedData = "UE_IDENTITY"

// TS 29.514 clause 5.6.2.31
type UEIdentityInfo struct {
	GPSI string `json:"gpsi,omitempty"`
	PEI  string `json:"pei,omitempty"`
	SUPI string `json:"supi,omitempty"`
}

// TS 29.514 clause 5.6.2.5
type AppSessionContextUpdateData struct {
	AFAppID       string                    `json:"afAppId,omitempty"`
	EvSubsc       *EventsSubscReqData       `json:"evSubsc,omitempty"`
	MedComponents map[string]MediaComponent `json:"medComponents,omitempty"`
	McpttID       string                    `json:"mcpttId,omitempty"`
	ResPrio       ReservPriority            `json:"resPrio,omitempty"`
	SipForkInd    SipForkingIndication      `json:"sipForkInd,omitempty"`
}

// TS 29.514 clause 5.6.2.43
type AppSessionContextUpdateDataPatch struct {
	AscReqData *AppSessionContextUpdateData `json:"ascReqData,omitempty"`
}

// TS 29.514 clause 5.6.2.7
// TS 29.514 clause 5.6.2.26
type MediaComponent struct {
	Codecs      []CodecData                  `json:"codecs,omitempty"`
	FStatus     FlowStatus                   `json:"fStatus,omitempty"`
	MarBwDl     *BitRate                     `json:"marBwDl,omitempty"`
	MarBwUl     *BitRate                     `json:"marBwUl,omitempty"`
	MedCompN    uint32                       `json:"medCompN"`
	MedSubComps map[string]MediaSubComponent `json:"medSubComps,omitempty"`
	MedType     MediaType                    `json:"medType,omitempty"`
	RRBw        *BitRate                     `json:"rrBw,omitempty"`
	RSBw        *BitRate                     `json:"rsBw,omitempty"`
}

// TS 29.514 clause 5.6.2.8
// TS 29.514 clause 5.6.2.27
type MediaSubComponent struct {
	FNum      uint32            `json:"fNum"`
	FDescs    []FlowDescription `json:"fDescs,omitempty"`
	FStatus   FlowStatus        `json:"fStatus,omitempty"`
	FlowUsage FlowUsage         `json:"flowUsage,omitempty"`
}

// TS 29.514 clause 5.6.3.2
// TS 29.214 clause 5.3.8
type FlowDescription = string

// TS 29.514 clause 5.6.3.2
// TS 29.214 clause 5.3.7
type CodecData = string

// TS 29.514 clause 5.6.2.6
// TS 29.514 clause 5.6.2.25
type EventsSubscReqData struct {
	Events   []AfEventSubscription `json:"events"`
	NotifURI string                `json:"notifUri,omitempty"`
	ReqAnis  []RequiredAccessInfo  `json:"reqAnis,omitempty"`
}

// TS 29.514 clause 5.6.3.15
type RequiredAccessInfo string

const (
	AccessInfoUserLocation RequiredAccessInfo = "USER_LOCATION"
	AccessInfoUETimeZone   RequiredAccessInfo = "UE_TIME_ZONE"
)

// TS 29.514 clause 4.2.2.14
type NetLocAccessSupport string

const (
	NetLocANRNotSupported NetLocAccessSupport = "ANR_NOT_SUPPORTED"
	NetLocLocNotSupported NetLocAccessSupport = "LOC_NOT_SUPPORTED"
	NetLocTZRNotSupported NetLocAccessSupport = "TZR_NOT_SUPPORTED"
)

// TS 29.571 clause 5.4.4.7
type UserLocation struct {
	EutraLocation *EutraLocation `json:"eutraLocation,omitempty"`
	NrLocation    *NrLocation    `json:"nrLocation,omitempty"`
}

// TS 29.571 clause 5.4.4.8
type EutraLocation struct {
	TAI                 Tai    `json:"tai"`
	ECGI                Ecgi   `json:"ecgi"`
	UELocationTimestamp string `json:"ueLocationTimestamp,omitempty"`
}

// TS 29.571 clause 5.4.4.9
type NrLocation struct {
	TAI                 Tai    `json:"tai"`
	NCGI                Ncgi   `json:"ncgi"`
	UELocationTimestamp string `json:"ueLocationTimestamp,omitempty"`
}

// TS 29.571 clause 5.4.4.4
type Tai struct {
	PlmnID PlmnIDNid `json:"plmnId"`
	TAC    string    `json:"tac"`
}

// TS 29.571 clause 5.4.4.5
type Ecgi struct {
	PlmnID      PlmnIDNid `json:"plmnId"`
	EutraCellID string    `json:"eutraCellId"`
}

// TS 29.571 clause 5.4.4.6
type Ncgi struct {
	PlmnID   PlmnIDNid `json:"plmnId"`
	NrCellID string    `json:"nrCellId"`
}

// TS 29.514 clause 5.6.2.10
type AfEventSubscription struct {
	Event       AfEvent       `json:"event"`
	NotifMethod AfNotifMethod `json:"notifMethod,omitempty"`
}

// TS 29.514 clause 5.6.2.9
type EventsNotification struct {
	AccessType                string                        `json:"accessType,omitempty"`
	AnChargAddr               *AccNetChargingAddress        `json:"anChargAddr,omitempty"`
	AnChargIDs                []AccessNetChargingIdentifier `json:"anChargIds,omitempty"`
	AnGwAddr                  *AnGwAddress                  `json:"anGwAddr,omitempty"`
	EvSubsURI                 string                        `json:"evSubsUri"`
	EvNotifs                  []AfEventNotification         `json:"evNotifs"`
	FailedResourcAllocReports []ResourcesAllocationInfo     `json:"failedResourcAllocReports,omitempty"`
	SuccResourcAllocReports   []ResourcesAllocationInfo     `json:"succResourcAllocReports,omitempty"`
	PLMNID                    *PlmnIDNid                    `json:"plmnId,omitempty"`
	QncReports                []QosNotificationControlInfo  `json:"qncReports,omitempty"`
	RanNasRelCauses           []json.RawMessage             `json:"ranNasRelCauses,omitempty"`
	RatType                   string                        `json:"ratType,omitempty"`
	NoNetLocSupp              NetLocAccessSupport           `json:"noNetLocSupp,omitempty"`
	UELoc                     *UserLocation                 `json:"ueLoc,omitempty"`
	UELocTime                 string                        `json:"ueLocTime,omitempty"`
	UETimeZone                string                        `json:"ueTimeZone,omitempty"`
}

// TS 29.514 clause 5.6.2.11
type AfEventNotification struct {
	Event      AfEvent `json:"event"`
	Flows      []Flows `json:"flows,omitempty"`
	RetryAfter *uint32 `json:"retryAfter,omitempty"`
}

// TS 29.514 clause 5.6.2.21
type Flows struct {
	FNums    []uint32 `json:"fNums,omitempty"`
	MedCompN uint32   `json:"medCompN"`
}

// TS 29.514 clause 5.6.2.14
type ResourcesAllocationInfo struct {
	McResourcStatus MediaComponentResourcesStatus `json:"mcResourcStatus,omitempty"`
	Flows           []Flows                       `json:"flows,omitempty"`
	AltSerReq       string                        `json:"altSerReq,omitempty"`
}

// TS 29.514 clause 5.6.2.15
type QosNotificationControlInfo struct {
	NotifType QosNotifType `json:"notifType"`
	Flows     []Flows      `json:"flows,omitempty"`
	AltSerReq string       `json:"altSerReq,omitempty"`
}

// TS 29.571 clause 5.4.4.2
type Snssai struct {
	SST uint8  `json:"sst"`
	SD  string `json:"sd,omitempty"`
}

// TS 29.571 clause 5.4.4.33
type PlmnIDNid struct {
	MCC string `json:"mcc"`
	MNC string `json:"mnc"`
	NID string `json:"nid,omitempty"`
}

// TS 29.514 clause 5.6.2.32
type AccessNetChargingIdentifier struct {
	AccNetChaIDValue    *uint32 `json:"accNetChaIdValue,omitempty"`
	AccNetChargIDString string  `json:"accNetChargIdString,omitempty"`
	Flows               []Flows `json:"flows,omitempty"`
}

// TS 29.512
type AccNetChargingAddress struct {
	AnChargIPv4Addr netip.Addr `json:"anChargIpv4Addr,omitzero"`
	AnChargIPv6Addr netip.Addr `json:"anChargIpv6Addr,omitzero"`
}

// TS 29.514 clause 5.6.2.20
type AnGwAddress struct {
	AnGwIPv4Addr netip.Addr `json:"anGwIpv4Addr,omitzero"`
	AnGwIPv6Addr netip.Addr `json:"anGwIpv6Addr,omitzero"`
}

// TS 29.514 clause 5.6.2.12
type TerminationInfo struct {
	TermCause TerminationCause `json:"termCause"`
	ResURI    string           `json:"resUri"`
}

// TS 29.571 clause 5.2.4.1
// TS 29.514 clause 5.6.2.29
type ProblemDetails struct {
	Type              string            `json:"type,omitempty"`
	Title             string            `json:"title,omitempty"`
	Status            int               `json:"status,omitempty"`
	Detail            string            `json:"detail,omitempty"`
	Instance          string            `json:"instance,omitempty"`
	Cause             string            `json:"cause,omitempty"`
	InvalidParams     []InvalidParam    `json:"invalidParams,omitempty"`
	SupportedFeatures SupportedFeatures `json:"supportedFeatures,omitempty"`

	AcceptableServInfo *AcceptableServiceInfo `json:"acceptableServInfo,omitempty"`
}

// TS 29.514 clause 5.6.2.30
type AcceptableServiceInfo struct {
	AccBwMedComps map[string]MediaComponent `json:"accBwMedComps,omitempty"`
	MarBwUl       *BitRate                  `json:"marBwUl,omitempty"`
	MarBwDl       *BitRate                  `json:"marBwDl,omitempty"`
}

// TS 29.571 clause 5.2.4.6
type InvalidParam struct {
	Param  string `json:"param"`
	Reason string `json:"reason,omitempty"`
}

// TS 29.514 clause 5.6.3.7
type AfEvent string

const (
	EventAccessTypeChange              AfEvent = "ACCESS_TYPE_CHANGE"
	EventANIReport                     AfEvent = "ANI_REPORT"
	EventChargingCorrelation           AfEvent = "CHARGING_CORRELATION"
	EventFailedResourcesAllocation     AfEvent = "FAILED_RESOURCES_ALLOCATION"
	EventPLMNChange                    AfEvent = "PLMN_CHG"
	EventQoSNotif                      AfEvent = "QOS_NOTIF"
	EventRANNASCause                   AfEvent = "RAN_NAS_CAUSE"
	EventSuccessfulResourcesAllocation AfEvent = "SUCCESSFUL_RESOURCES_ALLOCATION"
)

// TS 29.514 clause 5.6.3.8
type AfNotifMethod string

const (
	NotifEventDetection AfNotifMethod = "EVENT_DETECTION"
	NotifOneTime        AfNotifMethod = "ONE_TIME"
	NotifPeriodic       AfNotifMethod = "PERIODIC"
)

// TS 29.514 clause 5.6.3.12
type FlowStatus string

const (
	FlowEnabledUplink   FlowStatus = "ENABLED-UPLINK"
	FlowEnabledDownlink FlowStatus = "ENABLED-DOWNLINK"
	FlowEnabled         FlowStatus = "ENABLED"
	FlowDisabled        FlowStatus = "DISABLED"
	FlowRemoved         FlowStatus = "REMOVED"
)

// TS 29.514 clause 5.6.3.3
type MediaType string

const (
	MediaAudio       MediaType = "AUDIO"
	MediaVideo       MediaType = "VIDEO"
	MediaData        MediaType = "DATA"
	MediaApplication MediaType = "APPLICATION"
	MediaControl     MediaType = "CONTROL"
	MediaText        MediaType = "TEXT"
	MediaMessage     MediaType = "MESSAGE"
	MediaOther       MediaType = "OTHER"
)

// TS 29.514 clause 5.6.3.14
type FlowUsage string

const (
	FlowUsageNoInfo       FlowUsage = "NO_INFO"
	FlowUsageRTCP         FlowUsage = "RTCP"
	FlowUsageAFSignalling FlowUsage = "AF_SIGNALLING"
)

// TS 29.514 clause 5.6.3.10
type TerminationCause string

const (
	TerminationAllSDFDeactivation            TerminationCause = "ALL_SDF_DEACTIVATION"
	TerminationPDUSessionTermination         TerminationCause = "PDU_SESSION_TERMINATION"
	TerminationPSToCSHO                      TerminationCause = "PS_TO_CS_HO"
	TerminationInsufficientServerResources   TerminationCause = "INSUFFICIENT_SERVER_RESOURCES"
	TerminationInsufficientQoSFlowResources  TerminationCause = "INSUFFICIENT_QOS_FLOW_RESOURCES"
	TerminationSponsoredDataDisallowed       TerminationCause = "SPONSORED_DATA_CONNECTIVITY_DISALLOWED"
	TerminationRequestQoSNotSupportedInPLMN  TerminationCause = "REQUEST_QOS_NOT_SUPPORTED_IN_PLMN"
	TerminationUEAddrRelease                 TerminationCause = "UE_ADDR_RELEASE"
	TerminationSMFFailure                    TerminationCause = "SMF_FAILURE"
	TerminationReflectiveQoSNotSupportedInUE TerminationCause = "REFLECTIVE_QOS_NOT_SUPPORTED_IN_UE"
)

// TS 29.514 clause 5.6.3.9
type QosNotifType string

const (
	QoSGuaranteed      QosNotifType = "GUARANTEED"
	QoSNotGuaranteed   QosNotifType = "NOT_GUARANTEED"
	QoSNotGuaranteedDL QosNotifType = "NOT_GUARANTEED_DL"
	QoSNotGuaranteedUL QosNotifType = "NOT_GUARANTEED_UL"
)

// TS 29.514 clause 5.6.3.17
type SipForkingIndication string

const (
	ForkingSingleDialogue   SipForkingIndication = "SINGLE_DIALOGUE"
	ForkingSeveralDialogues SipForkingIndication = "SEVERAL_DIALOGUES"
)

// TS 29.514 clause 5.6.3.4
type ReservPriority string

func Prio(n int) ReservPriority {
	return ReservPriority("PRIO_" + strconv.Itoa(n))
}

// TS 29.514 clause 5.6.3.13
type MediaComponentResourcesStatus string

const (
	ResourcesActive   MediaComponentResourcesStatus = "ACTIVE"
	ResourcesInactive MediaComponentResourcesStatus = "INACTIVE"
)
