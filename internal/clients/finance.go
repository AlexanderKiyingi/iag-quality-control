package clients

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Finance is iag-finance, which owns the stock item master. QC staff rarely
// hold a finance permission, so QC reads items with its own service login.
type Finance struct {
	baseClient
}

func NewFinance(baseURL, tokenURL, clientID, clientSecret string) *Finance {
	return &Finance{baseClient: newBase(baseURL, tokenURL, clientID, clientSecret, "iag.finance")}
}

func (c *Finance) Enabled() bool { return c != nil && c.enabled() }

// StockItem is what QC needs of a finance stock item.
type StockItem struct {
	Code          string `json:"code"`
	Name          string `json:"name"`
	UOM           string `json:"uom"`
	MaterialClass string `json:"material_class"`
	CategoryCode  string `json:"category_code"`
	Description   string `json:"description"`
	Status        string `json:"status"`
	QCRequired    bool   `json:"qc_required"`
	QCStatus      string `json:"qc_status"`
	CreatedAt     string `json:"created_at"`
}

const (
	stockItemPage     = 1000 // finance's cap for one page
	maxStockItemPages = 20
)

func (c *Finance) stockItems(ctx context.Context, q url.Values) ([]StockItem, error) {
	var out struct {
		Items []StockItem `json:"items"`
	}
	if _, _, err := c.doJSON(ctx, http.MethodGet, "/v1/stock-items?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// QCItems lists the items in use or being set up that need QC's approval.
// Retired items are left out: there is nothing left to approve.
func (c *Finance) QCItems(ctx context.Context) ([]StockItem, error) {
	out := []StockItem{}
	for page := 0; page < maxStockItemPages; page++ {
		items, err := c.stockItems(ctx, url.Values{
			"limit":  {strconv.Itoa(stockItemPage)},
			"offset": {strconv.Itoa(page * stockItemPage)},
		})
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			if it.QCRequired && it.Status != "retired" {
				out = append(out, it)
			}
		}
		if len(items) < stockItemPage {
			break
		}
	}
	return out, nil
}

// StockItem reads one item by code, nil when finance has none. It asks the
// list with ?codes= because a code may contain "/".
func (c *Finance) StockItem(ctx context.Context, code string) (*StockItem, error) {
	items, err := c.stockItems(ctx, url.Values{"codes": {code}})
	if err != nil {
		return nil, err
	}
	for i := range items {
		if strings.EqualFold(items[i].Code, code) {
			return &items[i], nil
		}
	}
	return nil, nil
}
