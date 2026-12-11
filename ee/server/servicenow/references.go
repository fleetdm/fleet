package servicenow

import (
	"context"
	"strings"
	"sync"

	"github.com/fleetdm/fleet/v4/server/fleet"
	"github.com/fleetdm/fleet/v4/server/service/externalsvc"
)

const (
	tableUser       = "sys_user"
	tableCompany    = "core_company"
	tableDepartment = "cmn_department"
	tableModel      = "cmdb_hardware_product_model"
	// tableModelAlias and fieldIdPUserID are created by the customer's
	// ServiceNow admin, so these names are part of the setup guide.
	tableModelAlias = "u_fleet_model_alias"
	fieldIdPUserID  = "u_idp_user_id"

	unmappedModel = "Unmapped (Fleet)"
	// appleVendor is what Macs report. iPhones and iPads report no vendor.
	appleVendor = "Apple Inc."
)

// references resolves the users, companies, departments, and hardware models
// a computer points to. ServiceNow stores a name it can't resolve as a broken
// reference without an error, so Fleet only ever sends IDs it looked up, and
// never creates these records.
type references struct {
	client       *externalsvc.ServiceNow
	idpUserField bool
	// aliases maps a vendor and model, or a model alone, to a hardware model.
	aliases  map[string]string
	unmapped string

	mu     sync.Mutex
	byName map[string]string
}

func newReferences(ctx context.Context, client *externalsvc.ServiceNow) (*references, error) {
	refs := &references{client: client, aliases: map[string]string{}, byName: map[string]string{}}

	var err error
	if refs.idpUserField, err = client.FieldExists(ctx, tableUser, fieldIdPUserID); err != nil {
		return nil, err
	}

	hasAliases, err := client.TableExists(ctx, tableModelAlias)
	if err != nil {
		return nil, err
	}
	if hasAliases {
		rows, err := client.Query(ctx, tableModelAlias, "", "u_manufacturer", "u_fleet_model", "u_model")
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			model, target := strings.ToLower(row["u_fleet_model"]), row["u_model"]
			if model == "" || target == "" {
				continue
			}
			refs.aliases[strings.ToLower(row["u_manufacturer"])+"\x00"+model] = target
			if _, ok := refs.aliases[model]; !ok {
				refs.aliases[model] = target
			}
		}
	}

	if refs.unmapped, err = refs.named(ctx, tableModel, unmappedModel); err != nil {
		return nil, err
	}
	return refs, nil
}

// eq and in build encoded query conditions. A caret separates conditions, so
// a literal one is doubled.
func eq(field, value string) string {
	return field + "=" + strings.ReplaceAll(value, "^", "^^")
}

func in(field string, values []string) string {
	return field + "IN" + strings.Join(values, ",")
}

// named returns the ID of the record with that name, or with that model
// number for hardware models. Lookups repeat across hosts, so both hits and
// misses are kept for the run.
func (refs *references) named(ctx context.Context, table, name string) (string, error) {
	if name == "" {
		return "", nil
	}
	refs.mu.Lock()
	defer refs.mu.Unlock()

	key := table + "\x00" + strings.ToLower(name)
	if id, ok := refs.byName[key]; ok {
		return id, nil
	}
	query, fields := eq("name", name), []string{"sys_id", "name"}
	if table == tableModel {
		query += "^OR" + eq("model_number", name)
		fields = append(fields, "model_number")
	}
	rows, err := refs.client.Query(ctx, table, query, fields...)
	if err != nil {
		return "", err
	}
	id := ""
	for _, row := range rows {
		if strings.EqualFold(row["name"], name) || strings.EqualFold(row["model_number"], name) {
			id = row["sys_id"]
			break
		}
	}
	refs.byName[key] = id
	return id, nil
}

func (refs *references) company(ctx context.Context, h *fleet.ServiceNowHost) (string, error) {
	if !fleet.IsApplePlatform(h.Platform) {
		return refs.named(ctx, tableCompany, h.HardwareVendor)
	}
	for _, name := range []string{appleVendor, "Apple"} {
		if id, err := refs.named(ctx, tableCompany, name); id != "" || err != nil {
			return id, err
		}
	}
	return "", nil
}

func (refs *references) model(ctx context.Context, h *fleet.ServiceNowHost) (string, error) {
	if h.HardwareModel == "" {
		return "", nil
	}
	model := strings.ToLower(h.HardwareModel)
	apple := fleet.IsApplePlatform(h.Platform)

	aliasKey := strings.ToLower(h.HardwareVendor) + "\x00" + model
	if apple {
		aliasKey = model
	}
	if id, ok := refs.aliases[aliasKey]; ok {
		return id, nil
	}

	names := []string{h.HardwareModel}
	if apple {
		names = []string{fleet.AppleHardwareModelsToMarketingNames[h.HardwareModel], h.HardwareModel}
	}
	for _, name := range names {
		if id, err := refs.named(ctx, tableModel, name); id != "" || err != nil {
			return id, err
		}
	}
	return refs.unmapped, nil
}

// users returns the ServiceNow user for each value of a field, with one
// request for the whole page of hosts. Values are keyed in lowercase.
func (refs *references) users(ctx context.Context, field string, values map[string]string) (map[string]string, error) {
	found := map[string]string{}
	var wanted []string
	for _, value := range values {
		// These would split the list of values in the query.
		if !strings.ContainsAny(value, ",^") {
			wanted = append(wanted, value)
		}
	}
	if len(wanted) == 0 {
		return found, nil
	}
	err := refs.client.QueryPages(ctx, tableUser, in(field, wanted), []string{"sys_id", field}, func(page []map[string]string) bool {
		for _, row := range page {
			value := strings.ToLower(row[field])
			if _, ok := values[value]; !ok {
				// ServiceNow dropped the filter and is returning every user.
				return false
			}
			if _, ok := found[value]; !ok {
				found[value] = row["sys_id"]
			}
		}
		return true
	})
	return found, err
}

// resolve adds the reference fields to each computer's values. A reference
// with no match is left out, which leaves the field in ServiceNow as it is.
func (refs *references) resolve(ctx context.Context, computers []*computer) error {
	idpIDs, emails := map[string]string{}, map[string]string{}
	for _, c := range computers {
		if id := c.host.IdPUserID; id != nil && *id != "" && refs.idpUserField {
			idpIDs[strings.ToLower(*id)] = *id
		}
		for _, email := range []*string{c.host.CustomEmail, c.host.ChromeEmail} {
			if email != nil && *email != "" {
				emails[strings.ToLower(*email)] = *email
			}
		}
	}
	byIdPID, err := refs.users(ctx, fieldIdPUserID, idpIDs)
	if err != nil {
		return err
	}
	byEmail, err := refs.users(ctx, "email", emails)
	if err != nil {
		return err
	}

	for _, c := range computers {
		h := c.host
		set := func(field, id string) {
			if id != "" {
				c.values[field] = id
			}
		}

		// Assigned to: IdP user ID, then the custom email, then the first Chrome profile email.
		for _, match := range []struct {
			users map[string]string
			value *string
		}{{byIdPID, h.IdPUserID}, {byEmail, h.CustomEmail}, {byEmail, h.ChromeEmail}} {
			if match.value == nil {
				continue
			}
			if id := match.users[strings.ToLower(*match.value)]; id != "" {
				set("assigned_to", id)
				break
			}
		}

		if h.Department != nil {
			id, err := refs.named(ctx, tableDepartment, *h.Department)
			if err != nil {
				return err
			}
			set("department", id)
		}
		id, err := refs.company(ctx, h)
		if err != nil {
			return err
		}
		set("manufacturer", id)
		if id, err = refs.model(ctx, h); err != nil {
			return err
		}
		set("model_id", id)
	}
	return nil
}
