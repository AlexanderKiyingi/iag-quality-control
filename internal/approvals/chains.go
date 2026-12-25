package approvals

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alvor-technologies/iag-platform-go/approvalchain"
	"github.com/alvor-technologies/iag-platform-go/approvalchain/chainstore"
)

// ServiceName is what quality control's chains are stored under.
const ServiceName = "quality-control"

// Chain keys.
const (
	// ChainCertification walks a certification request: one desk per stage.
	ChainCertification = "certification"
	// ChainRelease decides who may approve (sign) a batch release decision.
	ChainRelease = "release.decision"
)

// Permissions the seeded desks hold today.
const (
	PermApproveCertification = "qc.approve_certification"
	PermDecideRelease        = "qc.decide_release"
)

// Certification desk keys are the stage names stored on the request, so a
// stored stage is also the desk the request sits on.
const (
	DeskQCReview    = "qc_review"
	DeskOpsApproval = "ops_approval"
	DeskCEOSignoff  = "ceo_signoff"
	DeskCoAIssued   = "coa_issued"
)

// TerminalStage is the stage a request carries once every desk has passed.
const TerminalStage = "export_ready"

func certDesk(key, label, action, status string) approvalchain.Desk {
	return approvalchain.Desk{
		Key: approvalchain.DeskKey(key), Label: label,
		// Today every stage needs the same permission and nothing else, so
		// anyone holding it holds every desk.
		RolePatterns:   []string{".+"},
		RequiredPerm:   PermApproveCertification,
		AllowRequester: true,
		ActionLabel:    action, StatusLabel: status,
	}
}

// Defaults are the chains as the code behaved before they were stored.
func Defaults() []chainstore.Default {
	return []chainstore.Default{
		{
			Chain: approvalchain.Chain{
				Key:   ChainCertification,
				Label: "QC review → Operations approval → CEO sign-off → CoA issued → Export ready",
				Desks: []approvalchain.Desk{
					certDesk(DeskQCReview, "QC review", "Approve", "QC reviewed"),
					certDesk(DeskOpsApproval, "Operations approval", "Approve", "Operations approved"),
					certDesk(DeskCEOSignoff, "CEO sign-off", "Sign off", "CEO signed off"),
					certDesk(DeskCoAIssued, "CoA issued", "Confirm", "CoA issued"),
				},
				TerminalLabel: "Export ready",
			},
			// The CEO sign-off stage is where the CoA is created.
			RequiredDesks: []approvalchain.DeskKey{DeskCEOSignoff},
			MovesMoney:    false,
		},
		{
			Chain: approvalchain.Chain{
				Key:   ChainRelease,
				Label: "Release approver → Approved",
				Desks: []approvalchain.Desk{{
					Key: "release_approver", Label: "Release approver",
					RolePatterns: []string{".+"}, RequiredPerm: PermDecideRelease,
					AllowRequester: true,
					ActionLabel:    "Approve release", StatusLabel: "Release approved",
				}},
				TerminalLabel: "Approved",
			},
			// A release moves stock, not money.
			MovesMoney: false,
		},
	}
}

// NewStore creates the chain store, its tables, and seeds the defaults.
func NewStore(ctx context.Context, pool *pgxpool.Pool) (*chainstore.Store, error) {
	st, err := chainstore.New(pool, ServiceName, Defaults())
	if err != nil {
		return nil, err
	}
	if err := st.EnsureSchema(ctx); err != nil {
		return nil, fmt.Errorf("approval chains schema: %w", err)
	}
	if err := st.Seed(ctx); err != nil {
		return nil, fmt.Errorf("approval chains seed: %w", err)
	}
	return st, nil
}
