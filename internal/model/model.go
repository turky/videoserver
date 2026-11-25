// Package model holds domain types shared across packages.
package model

import "videoserver/internal/config"

// Channel is one receivable service (a "局").
type Channel struct {
	Type              config.BroadcastType `json:"type"`
	Channel           string               `json:"channel"` // recpt1 channel: "27", "BS15_0", "CS2"
	NetworkID         int                  `json:"network_id"`
	TransportStreamID int                  `json:"transport_stream_id"`
	ServiceID         int                  `json:"service_id"`
	Name              string               `json:"name"`
}

// Key identifies a service uniquely across broadcast types.
type ServiceKey struct {
	NetworkID int
	ServiceID int
}

func (c Channel) Key() ServiceKey { return ServiceKey{c.NetworkID, c.ServiceID} }
