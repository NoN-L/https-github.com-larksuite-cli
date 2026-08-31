// Copyright (c) 2026 Lark Technologies Pte. Ltd.
// SPDX-License-Identifier: MIT

// Package imrelation defines the sync-to-chat relation shared by IM output paths.
package imrelation

import "encoding/json"

// Relation links a source thread reply with the message synchronized to chat.
type Relation struct {
	Type             int    `json:"type" desc:"Relation type: 1 is the synchronized chat message; 2 is the source thread reply"`
	ThreadID         string `json:"thread_id,omitempty" desc:"Root thread ID; present for the synchronized chat message"`
	RelatedMessageID string `json:"related_message_id" desc:"Message ID at the other side of the relation" kind:"message_id"`
	extra            map[string]json.RawMessage
}

// UnmarshalJSON decodes known relation fields and retains unknown fields for forward compatibility.
func (r *Relation) UnmarshalJSON(data []byte) error {
	type knownFields Relation
	if err := json.Unmarshal(data, (*knownFields)(r)); err != nil {
		return err
	}
	if err := json.Unmarshal(data, &r.extra); err != nil {
		return err
	}
	delete(r.extra, "type")
	delete(r.extra, "thread_id")
	delete(r.extra, "related_message_id")
	return nil
}

// MarshalJSON emits known relation fields together with retained unknown fields.
func (r Relation) MarshalJSON() ([]byte, error) {
	type knownFields Relation
	known, err := json.Marshal(knownFields(r))
	if err != nil {
		return nil, err
	}
	fields := make(map[string]json.RawMessage, len(r.extra)+3)
	for key, value := range r.extra {
		fields[key] = value
	}
	if err := json.Unmarshal(known, &fields); err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}
