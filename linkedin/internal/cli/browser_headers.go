package cli

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	voyagerClientVersion  = "1.13.49047"
	flagshipClientVersion = "0.2.9493"
	browserFeedReferer    = "https://www.linkedin.com/feed/foryou/"
	browserPreloadReferer = "https://www.linkedin.com/preload/?_bprMode=vanilla"
)

type browserTrack struct {
	ClientVersion  string `json:"clientVersion"`
	MPVersion      string `json:"mpVersion"`
	OSName         string `json:"osName"`
	TimezoneOffset int    `json:"timezoneOffset"`
	Timezone       string `json:"timezone"`
	DeviceForm     string `json:"deviceFormFactor"`
	MPName         string `json:"mpName"`
	DisplayDensity int    `json:"displayDensity"`
	DisplayWidth   int    `json:"displayWidth"`
	DisplayHeight  int    `json:"displayHeight"`
}

func localTimezone() (int, string) {
	now := time.Now()
	_, offset := now.Zone()
	name := ""
	if tz := strings.TrimPrefix(strings.TrimSpace(os.Getenv("TZ")), ":"); tz != "" {
		name = tz
	}
	if name == "" {
		if target, err := os.Readlink("/etc/localtime"); err == nil {
			if index := strings.Index(target, "zoneinfo/"); index >= 0 {
				name = target[index+len("zoneinfo/"):]
			}
		}
	}
	if name == "" {
		if data, err := os.ReadFile("/etc/timezone"); err == nil {
			name = strings.TrimSpace(string(data))
		}
	}
	if name == "" {
		name = "UTC"
	}
	return offset / 3600, name
}

func browserTrackHeader(flagship bool) string {
	offset, zone := localTimezone()
	version := voyagerClientVersion
	mpName := "voyager-web"
	if flagship {
		version = flagshipClientVersion
		mpName = "web"
	}
	encoded, _ := json.Marshal(browserTrack{
		ClientVersion: version, MPVersion: version, OSName: "web",
		TimezoneOffset: offset, Timezone: zone, DeviceForm: "DESKTOP", MPName: mpName,
		DisplayDensity: 2, DisplayWidth: 3456, DisplayHeight: 2234,
	})
	return string(encoded)
}

func randomBase64(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return base64.StdEncoding.EncodeToString(make([]byte, n))
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return strings.Repeat("0", n*2)
	}
	return hex.EncodeToString(buf)
}

func (c *linkedinClient) ensureBrowserIdentity() {
	if c.pageInstance != "" {
		return
	}
	tracking := randomBase64(16)
	c.pageInstanceTrackingID = tracking
	c.pageInstance = "urn:li:page:d_flagship3_feed;" + tracking
	c.applicationInstance = randomBase64(16)
	c.pageforestID = randomHex(16)
}

func (c *linkedinClient) pageInstanceFor(path string, flagship bool) string {
	if !flagship && strings.HasPrefix(path, "/voyager/api/") && c.pageInstanceTrackingID != "" {
		return "urn:li:page:d_flagship3_preload;" + c.pageInstanceTrackingID
	}
	return c.pageInstance
}

func defaultLinkedinReferer(path string) string {
	if strings.HasPrefix(path, "/voyager/api/") || strings.HasPrefix(path, "/voyagerMessagingGraphQL/") {
		return browserPreloadReferer
	}
	return browserFeedReferer
}

func (c *linkedinClient) addBrowserApiHeaders(req *http.Request) {
	header := req.Header
	path := req.URL.Path
	flagship := strings.HasPrefix(path, "/flagship-web/")
	if header.Get("X-Li-Lang") == "" {
		header.Set("X-Li-Lang", "en_US")
	}
	if header.Get("X-Restli-Protocol-Version") == "" {
		header.Set("X-Restli-Protocol-Version", "2.0.0")
	}
	if header.Get("X-Li-Track") == "" {
		header.Set("X-Li-Track", browserTrackHeader(flagship))
	}
	c.ensureBrowserIdentity()
	if header.Get("X-Li-Page-Instance") == "" {
		header.Set("X-Li-Page-Instance", c.pageInstanceFor(path, flagship))
	}
	if path == "/voyager/api/graphql" && header.Get("X-Li-Pem-Metadata") == "" {
		header.Set("X-Li-Pem-Metadata", "Voyager - Navigation=voyager-navigation")
	}
	if strings.HasPrefix(path, "/flagship-web/rsc-action/") {
		if header.Get("X-Li-Rsc-Stream") == "" {
			header.Set("X-Li-Rsc-Stream", "true")
		}
		if header.Get("X-Li-Application-Version") == "" {
			header.Set("X-Li-Application-Version", flagshipClientVersion)
		}
		if header.Get("X-Li-Page-Instance-Tracking-Id") == "" && c.pageInstanceTrackingID != "" {
			header.Set("X-Li-Page-Instance-Tracking-Id", c.pageInstanceTrackingID)
		}
		if header.Get("X-Li-Anchor-Page-Key") == "" {
			header.Set("X-Li-Anchor-Page-Key", "d_flagship3_feed")
		}
		if header.Get("X-Li-Application-Instance") == "" && c.applicationInstance != "" {
			header.Set("X-Li-Application-Instance", c.applicationInstance)
		}
		if header.Get("X-Li-Pageforestid") == "" && c.pageforestID != "" {
			header.Set("X-Li-Pageforestid", c.pageforestID)
		}
		if header.Get("X-Li-Sdui-Synced-Flags") == "" {
			header.Set("X-Li-Sdui-Synced-Flags", `{"messengerNile":false}`)
		}
		if header.Get("X-Li-Traceparent") == "" {
			traceID, spanID := c.pageforestID, randomHex(8)
			if traceID == "" {
				traceID = randomHex(16)
			}
			header.Set("X-Li-Traceparent", "00-"+traceID+"-"+spanID+"-00")
			header.Set("X-Li-Tracestate", "LinkedIn="+spanID)
		}
	}
}
