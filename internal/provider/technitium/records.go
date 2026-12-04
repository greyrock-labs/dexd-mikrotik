package technitium

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"

	"github.com/greyrock-labs/dexd-technitium/internal/dns"
	"github.com/greyrock-labs/dexd-technitium/internal/registry"
)

// maxTXTLen is the limit of one DNS character-string; dexd writes TXT values
// as a single string (splitText=false).
const maxTXTLen = 255

// ListRecords returns the zone's A, CNAME and TXT records, disabled ones
// included.
func (c *Client) ListRecords(ctx context.Context) ([]dns.Record, error) {
	raw, err := c.list(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]dns.Record, 0, len(raw))
	for _, r := range raw {
		rec := dns.Record{Name: strings.TrimSuffix(strings.ToLower(r.Name), "."), Type: r.Type, TTL: r.TTL}
		switch r.Type {
		case "A":
			rec.Value = r.RData.IPAddress
		case "CNAME":
			rec.Value = r.RData.CNAME
		case "TXT":
			rec.Value = r.RData.Text
		default:
			continue
		}
		// The ID keeps the name as Technitium returned it, so update and
		// delete address the stored record exactly.
		rec.ID = encodeID(recordKey{Type: r.Type, Name: r.Name, Value: rec.Value, TTL: r.TTL, Disabled: r.Disabled})
		out = append(out, rec)
	}
	slog.Debug("listed technitium records", "count", len(out))
	return out, nil
}

// CreateRecord adds a record. It never overwrites an existing RRset.
func (c *Client) CreateRecord(ctx context.Context, r dns.Record) (dns.Record, error) {
	if c.o.DryRun {
		slog.Info("[dry-run] would create record", "name", r.Name, "type", r.Type, "value", r.Value)
		return r, nil
	}
	form := c.baseForm(r.Type, r.Name)
	form.Set("overwrite", "false")
	form.Set("comments", Comment)
	setValue(form, r.Type, r.Value, false)
	ttl := r.TTL
	if ttl == 0 {
		ttl = c.o.DefaultTTL
	}
	if ttl > 0 {
		form.Set("ttl", strconv.Itoa(ttl))
	}
	if err := c.call(ctx, "add", pathAdd, form, nil); err != nil {
		return dns.Record{}, err
	}
	r.ID = encodeID(recordKey{Type: r.Type, Name: r.Name, Value: r.Value, TTL: ttl})
	slog.Info("created record", "name", r.Name, "type", r.Type, "value", r.Value)
	return r, nil
}

// UpdateRecord changes the value of the record r.ID identifies, in place,
// keeping its TTL and disabled flag.
func (c *Client) UpdateRecord(ctx context.Context, r dns.Record) (dns.Record, error) {
	k, err := decodeID(r.ID)
	if err != nil {
		return dns.Record{}, err
	}
	if c.o.DryRun {
		slog.Info("[dry-run] would update record", "name", k.Name, "type", k.Type, "from", k.Value, "to", r.Value)
		return r, nil
	}
	form := c.baseForm(k.Type, k.Name)
	setValue(form, k.Type, k.Value, false)
	setValue(form, k.Type, r.Value, true)
	form.Set("ttl", strconv.Itoa(k.TTL))
	form.Set("disable", strconv.FormatBool(k.Disabled))
	form.Set("comments", Comment)
	if err := c.call(ctx, "update", pathUpdate, form, nil); err != nil {
		return dns.Record{}, err
	}
	k.Value = r.Value
	r.ID = encodeID(k)
	slog.Info("updated record", "name", k.Name, "type", k.Type, "value", r.Value)
	return r, nil
}

// DeleteRecord removes exactly the record id identifies. Other records in
// the same RRset are untouched.
func (c *Client) DeleteRecord(ctx context.Context, id, name, recordType string) error {
	k, err := decodeID(id)
	if err != nil {
		return err
	}
	if c.o.DryRun {
		slog.Info("[dry-run] would delete record", "name", name, "type", recordType, "value", k.Value)
		return nil
	}
	form := c.baseForm(k.Type, k.Name)
	setValue(form, k.Type, k.Value, false)
	if err := c.call(ctx, "delete", pathDelete, form, nil); err != nil {
		return err
	}
	slog.Info("deleted record", "name", name, "type", recordType, "value", k.Value)
	return nil
}

// ValidateRecord rejects records dexd-technitium must not write: anything
// outside the zone or at its apex, wildcards, unsupported types and TXT
// values longer than one character-string.
func (c *Client) ValidateRecord(r dns.Record) error {
	unsupported := func(reason string) error {
		return &UnsupportedRecordError{Name: r.Name, RecordType: r.Type, Reason: reason}
	}
	if strings.Contains(r.Name, "*") {
		return unsupported("wildcard hostnames are not supported; use a concrete hostname")
	}
	switch r.Type {
	case "A", "CNAME":
		if !c.inZone(r.Name) {
			return unsupported(fmt.Sprintf("hostname is not inside zone %s (the zone apex is not managed)", c.o.Zone))
		}
		if txt := registry.TXTKey(c.o.TXTPrefix, r.Type, r.Name); !c.inZone(txt) {
			return unsupported(fmt.Sprintf("ownership TXT name %s is not inside zone %s", txt, c.o.Zone))
		}
	case "TXT":
		if !c.inZone(r.Name) {
			return unsupported(fmt.Sprintf("TXT name is not inside zone %s", c.o.Zone))
		}
		if len(r.Value) > maxTXTLen {
			return unsupported(fmt.Sprintf("TXT value is %d bytes, limit is %d", len(r.Value), maxTXTLen))
		}
	default:
		return unsupported("only A, CNAME and TXT are supported")
	}
	return nil
}

// inZone reports whether name is strictly below the zone apex.
func (c *Client) inZone(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), "."+c.o.Zone)
}

func (c *Client) baseForm(recordType, name string) url.Values {
	return url.Values{"domain": {name}, "zone": {c.o.Zone}, "type": {recordType}}
}

// setValue sets the current (newValue=false) or new value field for a type.
// A CNAME has one target, so both use the cname field.
func setValue(form url.Values, recordType, value string, newValue bool) {
	switch recordType {
	case "A":
		if newValue {
			form.Set("newIpAddress", value)
		} else {
			form.Set("ipAddress", value)
		}
	case "CNAME":
		form.Set("cname", value)
	case "TXT":
		if newValue {
			form.Set("newText", value)
		} else {
			form.Set("text", value)
		}
		form.Set("splitText", "false")
	}
}
