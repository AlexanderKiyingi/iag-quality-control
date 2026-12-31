package handlers

import (
	"os"
	"strings"

	"github.com/alvor-technologies/iag-platform-go/settings"

	"iag-quality-control/backend/internal/config"
)

// hiddenSettings are variables this service reads that IAG Admin does not
// list: secrets it must never show and platform plumbing (ports, audiences,
// topics, migrations) nobody should change from a settings page.
// settings_test.go fails when the service reads a variable that is in neither
// list.
var hiddenSettings = []string{
	"ENVIRONMENT", "SERVICE_NAME", "PORT", "DATABASE_URL", "AUTO_MIGRATE",
	"AUTH_MODE", "JWT_ISSUER", "JWKS_URL", "AUDIENCE", "SERVICE_CLIENT_ID", "SERVICE_CLIENT_SECRET",
	"KAFKA_CLIENT_ID", "KAFKA_QUALITY_TOPIC",
}

// SettingsRegistry describes Quality control's settings for IAG Admin
// (GET /api/v1/admin/settings).
func SettingsRegistry(c config.Config) *settings.Registry {
	return settings.New("iag-quality-control",
		// Approvals
		settings.Setting{
			Key: "APPROVAL_CHAINS_FROM_DB", Group: "Approvals", Kind: settings.Bool, Default: "false",
			Label:       "Use the approval chains set in IAG Admin",
			Description: "Approvals follow the chains admins edit in IAG Admin (who approves, in what order, above which amounts), each record keeping the chain version it started on. Off: the built-in rules apply. Turn on one service at a time after a rehearsal.",
			Critical:    true,
			Current:     func() any { return c.ApprovalChainsFromDB },
		},

		// Lab staff
		settings.Setting{
			Key: "QUALIFICATION_ENFORCEMENT", Group: "Lab staff", Kind: settings.Choice, Default: "warn",
			Choices:     []string{"off", "warn", "block"},
			Label:       "When a result is recorded by someone not qualified for the method",
			Description: "Off: not checked. Warn: recorded with a warning. Block: refused.",
			Current: func() any {
				switch c.QualificationEnforcement {
				case "off", "block":
					return c.QualificationEnforcement
				}
				return "warn"
			},
		},

		// Integrations
		settings.Setting{
			Key: "AUTO_VALIDATE_BATCH_SCM", Group: "Integrations", Kind: settings.Bool, Default: "false",
			Label:       "Check batches with Supply chain",
			Description: "Validate a sample's batch against the supply-chain (traceability) record.",
			ConnectsTo:  "traceability",
			Current:     func() any { return c.AutoValidateBatchSCM },
		},
		settings.Setting{
			Key: "AUTO_VALIDATE_EXPORT_LOT_SCM", Group: "Integrations", Kind: settings.Bool, Default: "false",
			Label:       "Check export lots with Supply chain",
			Description: "Validate an export lot against the supply-chain (traceability) record.",
			ConnectsTo:  "traceability",
			Current:     func() any { return c.AutoValidateExportLotSCM },
		},
		settings.Setting{
			Key: "INSTRUMENT_SYNC_INTERVAL", Group: "Integrations", Kind: settings.Duration, Default: "15m",
			Label:       "Re-read the instrument list every",
			Description: "How often instruments are refreshed from Maintenance. Only used when Maintenance is connected.",
			ConnectsTo:  "maintenance",
			Current:     func() any { return c.InstrumentSyncInterval.String() },
		},
		settings.Setting{
			Key: "UNITS_REFRESH_INTERVAL", Group: "Integrations", Kind: settings.Duration, Default: "15m",
			Label:       "Re-read Finance's units every",
			Description: "Only used when Finance is connected.",
			ConnectsTo:  "finance",
			Current:     func() any { return c.UnitsRefreshInterval.String() },
		},
		settings.Setting{
			Key: "KAFKA_REQUIRED", Group: "Integrations", Kind: settings.Bool, Default: "false",
			Label:       "Refuse work when the event bus is down",
			Description: "On: Quality control will not record changes it cannot announce on the event bus. Off: it carries on without announcing.",
			Current:     func() any { return c.KafkaRequired },
		},

		// Alerts
		settings.Setting{
			Key: "NOTIFY_CHANNEL", Group: "Alerts", Kind: settings.Text,
			Label:       "Send quality alerts by",
			Description: "Used when an alert's own route names no channel. Unset or unknown: email.",
			Current:     func() any { return strings.TrimSpace(os.Getenv("NOTIFY_CHANNEL")) },
		},
		settings.Setting{
			Key: "NOTIFY_DEFAULT_RECIPIENT", Group: "Alerts", Kind: settings.Text,
			Label:       "Send quality alerts to",
			Description: "Fallback recipient until the quality approvals audience is routed. Unset: alerts go to that audience only.",
			Current:     func() any { return strings.TrimSpace(os.Getenv("NOTIFY_DEFAULT_RECIPIENT")) },
		},

		// Connections
		settings.Setting{Key: "UPSTREAM_SUPPLY_CHAIN", Group: "Connections", Kind: settings.Address, ConnectsTo: "traceability",
			Label: "Supply chain address", Current: func() any { return c.UpstreamSCM }},
		settings.Setting{Key: "UPSTREAM_MES", Group: "Connections", Kind: settings.Address, ConnectsTo: "maintenance",
			Label: "Maintenance (MES) address", Current: func() any { return c.UpstreamMES }},
		settings.Setting{Key: "UPSTREAM_PRODUCTION", Group: "Connections", Kind: settings.Address, ConnectsTo: "production",
			Label: "Production address", Description: "Unset: a batch shows no production runs.", Current: func() any { return c.UpstreamProduction }},
		settings.Setting{Key: "UPSTREAM_ERP", Group: "Connections", Kind: settings.Address, ConnectsTo: "hr",
			Label: "HR address", Current: func() any { return c.UpstreamERP }},
		settings.Setting{Key: "UPSTREAM_FINANCE", Group: "Connections", Kind: settings.Address, ConnectsTo: "finance",
			Label: "Finance address", Description: "Unset: the built-in list of units is used.",
			Current: func() any { return c.UpstreamFinance }},
		settings.Setting{Key: "KAFKA_BROKERS", Group: "Connections", Kind: settings.Address,
			Label: "Event bus", Current: func() any { return c.KafkaBrokers }},
	)
}
