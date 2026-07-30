package main

import (
	_ "embed"
	"encoding/json"
)

// Byte limits shared with the bundled browser tracker. Counts are entries.
//
//go:embed fe_src/tracking-contract.json
var trackingContractJSON []byte

var trackingLimits = func() map[string]int {
	var limits map[string]int
	if err := json.Unmarshal(trackingContractJSON, &limits); err != nil {
		panic(err)
	}
	for _, key := range []string{"path", "referrer", "screenSize", "userAgent", "campaign", "eventName", "propKey", "propValue", "propCount"} {
		if limits[key] <= 0 {
			panic("missing tracking limit: " + key)
		}
	}
	return limits
}()

var (
	maxPathLen       = trackingLimits["path"]
	maxReferrerLen   = trackingLimits["referrer"]
	maxScreenSizeLen = trackingLimits["screenSize"]
	maxUserAgentLen  = trackingLimits["userAgent"]
	maxUTMLen        = trackingLimits["campaign"]
	MaxEventNameLen  = trackingLimits["eventName"]
	MaxPropKeyLen    = trackingLimits["propKey"]
	MaxPropValueLen  = trackingLimits["propValue"]
	MaxPropCount     = trackingLimits["propCount"]
)
