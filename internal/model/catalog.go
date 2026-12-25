package model

import (
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	MaxDescriptionRunes = 256
	MaxTagListItems     = 32
	MaxTagRunes         = 64
)

// NormalizeCatalog validates the embed catalog fields and returns them in
// their canonical form: trimmed description and sorted, trimmed tags.
func NormalizeCatalog(description string, tags []string) (string, []string, error) {
	description = strings.TrimSpace(description)
	if utf8.RuneCountInString(description) > MaxDescriptionRunes {
		return "", nil, fmt.Errorf("description must be at most %d characters", MaxDescriptionRunes)
	}
	if len(tags) > MaxTagListItems {
		return "", nil, fmt.Errorf("tag_list must contain at most %d items", MaxTagListItems)
	}
	seen := make(map[string]struct{}, len(tags))
	out := make([]string, 0, len(tags))
	for i, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			return "", nil, fmt.Errorf("tag_list[%d] must not be empty", i)
		}
		if utf8.RuneCountInString(tag) > MaxTagRunes {
			return "", nil, fmt.Errorf("tag_list[%d] must be at most %d characters", i, MaxTagRunes)
		}
		if _, ok := seen[tag]; ok {
			return "", nil, fmt.Errorf("tag_list[%d] %q is duplicated", i, tag)
		}
		seen[tag] = struct{}{}
		out = append(out, tag)
	}
	sort.Strings(out)
	return description, out, nil
}

// NormalizeCatalog validates and canonicalizes the node catalog fields in
// place.
func (r *NodeRegistration) NormalizeCatalog() error {
	description, tags, err := NormalizeCatalog(r.Description, r.TagList)
	if err != nil {
		return err
	}
	r.Description = description
	r.TagList = tags
	return nil
}

// EmbedInfo is the public, non-sensitive description of an embed node.
type EmbedInfo struct {
	NodeID      uint32   `json:"node_id"`
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Region      string   `json:"region,omitempty"`
	Online      bool     `json:"online"`
	TagList     []string `json:"tag_list,omitempty"`
}

// EmbedTopologyNode is the public projection of a node in embed discovery.
type EmbedTopologyNode struct {
	NodeID uint32 `json:"node_id"`
	Name   string `json:"name"`
	Type   string `json:"type"`
	Region string `json:"region,omitempty"`
	Online bool   `json:"online"`
}

// EmbedTopologyEdge is one directed online link measurement.
type EmbedTopologyEdge struct {
	From    uint32  `json:"from"`
	To      uint32  `json:"to"`
	RTTms   float64 `json:"rtt_ms"`
	Loss    float64 `json:"loss"`
	Jitter  float64 `json:"jitter"`
	Cost    float64 `json:"cost"`
	Updated int64   `json:"updated,omitempty"`
}

// EmbedTopologySnapshot is the sanitized topology returned to nodes.
type EmbedTopologySnapshot struct {
	Version string              `json:"version"`
	Nodes   []EmbedTopologyNode `json:"nodes"`
	Edges   []EmbedTopologyEdge `json:"edges"`
}

// EmbedList is the result of get_embed_list.
type EmbedList struct {
	Embeds   []EmbedInfo           `json:"embeds"`
	Topology EmbedTopologySnapshot `json:"topology"`
}
