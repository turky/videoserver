// Package model holds domain types shared across packages.
package model

import (
	"time"

	"videoserver/internal/config"
)

// Channel is one receivable service (a "局").
type Channel struct {
	ID                int64                `json:"id,omitempty"`
	Type              config.BroadcastType `json:"type"`
	Channel           string               `json:"channel"` // recpt1 channel: "27", "BS15_0", "CS2"
	NetworkID         int                  `json:"network_id"`
	TransportStreamID int                  `json:"transport_stream_id"`
	ServiceID         int                  `json:"service_id"`
	Name              string               `json:"name"`
	Enabled           bool                 `json:"enabled"`
}

// ServiceKey identifies a service uniquely across broadcast types.
type ServiceKey struct {
	NetworkID int
	ServiceID int
}

func (c Channel) Key() ServiceKey { return ServiceKey{c.NetworkID, c.ServiceID} }

// ProgramKey identifies one EPG event.
type ProgramKey struct {
	NetworkID int `json:"network_id"`
	ServiceID int `json:"service_id"`
	EventID   int `json:"event_id"`
}

type Program struct {
	ProgramKey
	Start      time.Time  `json:"start"`
	End        time.Time  `json:"end"`
	Title      string     `json:"title"`
	Detail     string     `json:"detail"`
	Extended   []ExtItem  `json:"extended"`
	Genre      string     `json:"genre"` // 最初のジャンル大分類
	Categories []Category `json:"categories"`
	Video      string     `json:"video"` // "HD 16:9"
	FreeCA     bool       `json:"free_ca"`
}

type ExtItem struct {
	Description string `json:"description"`
	Item        string `json:"item"`
}

type Category struct {
	Large  string `json:"large"`
	Middle string `json:"middle"`
}

// IsTVService reports whether a service is a regular TV service
// (excluding one-seg, data and radio services).
func IsTVService(bt config.BroadcastType, sid int) bool {
	switch bt {
	case config.GR:
		// ISDB-T service_id = 地域種別(2) | 県複フラグ(1) | 事業者識別(4) | service type(2) | number(7);
		// type 0 = TV, 1 = data, 3 = partial reception (one-seg).
		// e.g. 1024/1032/1048 (NHK/Eテレ/TBS) = TV, 1408 (0x580) = one-seg.
		return (sid>>7)&0x3 == 0
	case config.BS:
		// BS TV services use 101-399; 400-699 radio, 700+ data.
		return sid < 400
	}
	return true
}

type ReservationStatus string

const (
	StatusScheduled ReservationStatus = "scheduled"
	StatusRecording ReservationStatus = "recording"
	StatusDone      ReservationStatus = "done"
	StatusFailed    ReservationStatus = "failed"
	StatusCancelled ReservationStatus = "cancelled"
)

// Active reports whether the reservation still occupies (or will occupy) a tuner.
func (s ReservationStatus) Active() bool { return s == StatusScheduled || s == StatusRecording }

// Gets reports whether the program is (or will be) recorded: scheduled,
// recording or done. A cancelled or failed one does not, so its
// rebroadcast may still be reserved.
func (s ReservationStatus) Gets() bool { return s.Active() || s == StatusDone }

type Reservation struct {
	ID int64 `json:"id"`
	ProgramKey
	Type      config.BroadcastType `json:"type"`
	Title     string               `json:"title"`
	Start     time.Time            `json:"start"`
	End       time.Time            `json:"end"`
	Status    ReservationStatus    `json:"status"`
	Note      string               `json:"note"`
	CreatedAt time.Time            `json:"created_at"`
	// RuleID is the keyword rule that created the reservation (0 = manual).
	RuleID int64 `json:"rule_id,omitempty"`
	// Detail is the program description at reservation time (to recognize
	// rebroadcasts after the program has left the EPG).
	Detail string `json:"-"`
}

// KeywordRule reserves every upcoming program matching its condition
// (the same condition as the program search).
type KeywordRule struct {
	ID       int64                `json:"id"`
	Name     string               `json:"name"`
	Keyword  string               `json:"keyword"`
	Tags     []string             `json:"tags"`
	Genre    string               `json:"genre"`
	Type     config.BroadcastType `json:"type"` // "" = all
	Extended bool                 `json:"extended"`
	Enabled  bool                 `json:"enabled"`
	// SkipDuplicates: do not reserve an episode that already has an earlier
	// reservation or recording (rebroadcasts).
	SkipDuplicates bool `json:"skip_duplicates"`
	// CreatedAt / UpdatedAt are set by the database.
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Recording struct {
	ID            int64             `json:"id"`
	ReservationID int64             `json:"reservation_id"`
	Path          string            `json:"path"`
	Device        string            `json:"device"`
	StartedAt     time.Time         `json:"started_at"`
	EndedAt       time.Time         `json:"ended_at,omitzero"`
	Size          int64             `json:"size"`
	Status        ReservationStatus `json:"status"`
	Error         string            `json:"error"`
	Encode        Encode            `json:"encode"`
}

// EncodeStatus is the state of the MP4 encode of a recording.
type EncodeStatus string

const (
	EncodeNone      EncodeStatus = ""
	EncodeQueued    EncodeStatus = "queued"
	EncodeRunning   EncodeStatus = "running"
	EncodeDone      EncodeStatus = "done"
	EncodeFailed    EncodeStatus = "failed"
	EncodeCancelled EncodeStatus = "cancelled"
)

// Active reports whether the encode is waiting or running.
func (s EncodeStatus) Active() bool { return s == EncodeQueued || s == EncodeRunning }

type Encode struct {
	Status    EncodeStatus `json:"status"`
	Path      string       `json:"path"`
	Size      int64        `json:"size"`
	Error     string       `json:"error"`
	EncodedAt time.Time    `json:"encoded_at,omitzero"`
}
