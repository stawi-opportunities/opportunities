package sourcediscovery

import "github.com/stawi-opportunities/opportunities/pkg/telemetry"

func recordCCRequest(status int, err error) {
	class := "error"
	switch {
	case err != nil:
	case status >= 500:
		class = "5xx"
	case status >= 400:
		class = "4xx"
	case status >= 200:
		class = "2xx"
	}
	telemetry.RecordDiscoveryCCRequest(class)
}

func recordSampled(platform, outcome string) { telemetry.RecordDiscoverySampled(platform, outcome) }
