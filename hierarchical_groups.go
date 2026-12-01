package mixpanel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/mixpanel/mixpanel-go/v2/flags"
	"github.com/mixpanel/mixpanel-go/v2/internal/combinedid"
)

const (
	propertyUserID    = "$user_id"
	propertyCompanyID = "$company_id"

	// userIDGroupKey is the group key of a user profile on a hierarchical groups project.
	userIDGroupKey = "$user_id"
)

// groupOperations are the profile operations /groups supports. It has no $add, $append or $merge.
var groupOperations = []string{"$set", "$set_once", "$unset", "$union", "$remove", "$delete"}

var (
	// ErrInvalidIdentity is returned when an identity, or a company id, cannot be used for the
	// requested call: it is empty, it does not match how the client was configured, or it does
	// not name a profile.
	ErrInvalidIdentity = errors.New("invalid identity")

	// ErrUnsupportedHierarchicalOperation is returned on a hierarchical groups client for people
	// operations that have no /groups equivalent, such as PeopleIncrement and PeopleAppendListProperty,
	// and for Alias and Merge.
	ErrUnsupportedHierarchicalOperation = errors.New("operation not supported for hierarchical groups")

	// ErrCompanyRequired is returned on a hierarchical groups client for a group profile update
	// whose company is unknown. Pass one as a $company_id modifier.
	ErrCompanyRequired = errors.New("company required for hierarchical groups")
)

// MixpanelIdentity identifies who an event or profile update belongs to.
//
// Mixpanel resolves an identity from whichever of distinct_id, $user_id and $company_id an event
// carries, so any combination may be set. An empty string leaves a value
// unset, and unset values are never sent. At least one value is required, and a UserID or
// CompanyID made only of whitespace is refused; both are checked when the identity is used and
// return ErrInvalidIdentity.
//
// Because an empty UserID means unset, an identity with only CompanyID set (for example one whose
// UserID was left empty by mistake) is sent as a company-only identity, with no user. If that is
// not intended, check for empty ids before building one.
//
//	mixpanel.MixpanelIdentity{DistinctID: "user_123"}                // a plain distinct id
//	mixpanel.MixpanelIdentity{UserID: "user_123", CompanyID: "acme"} // hierarchical groups
//	mixpanel.MixpanelIdentity{CompanyID: "acme"}                     // a company, no user
//
// Which combinations are valid depends on the project, so the client rather than this type decides.
// On a hierarchical groups project the company is part of the user's identity: a UserID sent
// without a CompanyID resolves to a different user that nothing reconciles later, so include the
// company whenever the user has one. Events still send a user id without one as given; user profile
// updates need the company. A user who belongs to two companies is two users, by design.
//
// It is named MixpanelIdentity because this package already exports an Identity interface
// (Alias and Merge).
type MixpanelIdentity struct {
	// DistinctID is a distinct id Mixpanel resolves directly. On a hierarchical groups project
	// Mixpanel builds the distinct id from the user and company, so a raw distinct id names a
	// different, unrelated user that cannot be merged afterwards. Set one only when Mixpanel built
	// it, of the form $company:{company}|$user:{user}.
	DistinctID string
	// UserID is the user's id. On a hierarchical groups project it only needs to be unique within
	// the company.
	UserID string
	// CompanyID is the id of the top-level company, on a hierarchical groups project.
	CompanyID string
}

// IsHierarchical reports whether the identity names a company, which is what sends it down
// Mixpanel's hierarchical groups resolution.
func (i MixpanelIdentity) IsHierarchical() bool {
	return i.CompanyID != ""
}

func (i MixpanelIdentity) isEmpty() bool {
	return i.DistinctID == "" && i.UserID == "" && i.CompanyID == ""
}

// String lists the identity's set values, for error messages.
func (i MixpanelIdentity) String() string {
	var parts []string
	for _, f := range []struct{ name, value string }{
		{"DistinctID", i.DistinctID},
		{"UserID", i.UserID},
		{"CompanyID", i.CompanyID},
	} {
		if f.value != "" {
			parts = append(parts, f.name+"="+f.value)
		}
	}
	return "MixpanelIdentity{" + strings.Join(parts, ", ") + "}"
}

// FlagContext builds a feature flag evaluation context for the identity, so callers do not
// hand-write reserved keys such as $company_id. The ids go under the keys flags read, groups such
// as {"department": "finance"} at the top level, and customProperties, used by runtime targeting
// rules, under custom_properties. Either map may be nil.
//
//	fc := identity.FlagContext(nil, map[string]any{"plan": "enterprise"})
func (i MixpanelIdentity) FlagContext(groups, customProperties map[string]any) flags.FlagContext {
	fc := flags.FlagContext{}
	for key, value := range groups {
		fc[key] = value
	}
	for _, f := range []struct{ key, value string }{
		{"distinct_id", i.DistinctID},
		{propertyUserID, i.UserID},
		{propertyCompanyID, i.CompanyID},
	} {
		if f.value != "" {
			fc[f.key] = f.value
		}
	}
	if len(customProperties) > 0 {
		custom := make(map[string]any, len(customProperties))
		for key, value := range customProperties {
			custom[key] = value
		}
		fc["custom_properties"] = custom
	}
	return fc
}

// applyTo writes the identity's keys into properties, replacing caller-supplied values for the same
// keys. A key the identity leaves empty is not touched, so a caller-supplied value for it is kept.
func (i MixpanelIdentity) applyTo(properties map[string]any) {
	setIfPresent(properties, propertyDistinctID, i.DistinctID)
	setIfPresent(properties, propertyUserID, i.UserID)
	setIfPresent(properties, propertyCompanyID, i.CompanyID)
}

func setIfPresent(properties map[string]any, key, value string) {
	if value != "" {
		properties[key] = value
	}
}

// HierarchicalGroups marks the client as belonging to a project that uses hierarchical groups.
//
// Mixpanel then builds the distinct id from $user_id and $company_id, so prefer NewIdentityEvent
// with a MixpanelIdentity, which sends those properties. NewEvent still works, and Mixpanel
// accepts a distinct id it built itself, but a distinct id that is not in that form names a
// different user that nothing reconciles later.
//
// User profiles are group profiles keyed by $user_id, so they support only what /groups supports,
// and no request goes to /engage. PeopleIncrement and PeopleAppendListProperty return
// ErrUnsupportedHierarchicalOperation. The other distinct id People methods send to /groups when
// the distinct id has the form $company:{company}|$user:{user}, and return ErrInvalidIdentity for
// any other distinct id. The ByIdentity people methods address a profile without needing a
// distinct id. Group profile updates require a company: pass one as a $company_id modifier, or they return
// ErrCompanyRequired.
//
// Events are sent unchanged, except that Track and Import return ErrInvalidIdentity, and send
// nothing, for an event whose distinct id has the form $company:{company}|$user:{user} while its
// $company_id or $user_id property names a different company or user, or whose company or user is
// empty or only whitespace.
//
// Feature flags providers configured on the client, before or after this option, attribute
// exposure events by the context's $company_id and $user_id as well as by distinct_id.
func HierarchicalGroups() Options {
	return func(mixpanel *ApiClient) {
		mixpanel.hierarchicalGroups = true
		// Providers configured by an earlier option were built without hierarchical groups.
		if mixpanel.LocalFlags != nil {
			mixpanel.buildLocalFlags()
		}
		if mixpanel.RemoteFlags != nil {
			mixpanel.buildRemoteFlags()
		}
	}
}

// NewIdentityEvent creates a new mixpanel event for the given identity, for Track or Import.
//
// The identity's keys replace any values for the same keys in properties; a key the identity leaves
// empty is not touched, so a value the caller passed for it is sent as given. Other properties are
// kept, and properties itself is not modified. An identity without a DistinctID, and properties
// without a distinct_id, produce an event with no distinct_id; on a hierarchical groups project
// Mixpanel builds it from $user_id and $company_id.
//
// It returns ErrInvalidIdentity when the identity is empty, has a UserID or CompanyID made only of
// whitespace, or names a company on a client created without HierarchicalGroups. On a hierarchical
// groups client it also returns ErrInvalidIdentity for a DistinctID of the form
// $company:{company}|$user:{user} that names a company or user other than the identity's CompanyID
// or UserID.
func (a *ApiClient) NewIdentityEvent(name string, identity MixpanelIdentity, properties map[string]any) (*Event, error) {
	if err := a.requireIdentityMatchesProject(identity); err != nil {
		return nil, err
	}

	merged := make(map[string]any, len(properties)+6)
	for k, v := range properties {
		merged[k] = v
	}
	identity.applyTo(merged)
	merged[propertyToken] = a.token
	merged[propertyMpLib] = goLib
	merged[propertyLibVersion] = version

	return &Event{Name: name, Properties: merged}, nil
}

// PeopleSetByIdentity sets properties on the user profile for the given identity.
//
// An identity with a DistinctID is the same as PeopleSet for that distinct id, so on a hierarchical
// groups client the DistinctID must have the form $company:{company}|$user:{user}. On a
// hierarchical groups client an identity with a UserID and CompanyID updates the $user_id group
// profile within that company through /groups. An identity with a UserID but no CompanyID returns
// ErrCompanyRequired. Any other identity cannot name a profile and returns
// ErrInvalidIdentity. On a hierarchical groups client an identity whose DistinctID names a company
// or user other than its own CompanyID or UserID returns ErrInvalidIdentity, rather than updating
// the profile the DistinctID names.
//
// Hierarchical groups projects support set, set once, unset, union, remove and delete, so
// there is no ByIdentity variant of PeopleIncrement or PeopleAppendListProperty.
func (a *ApiClient) PeopleSetByIdentity(ctx context.Context, identity MixpanelIdentity, set map[string]any) error {
	userID, companyID, err := a.resolveProfile(identity)
	if err != nil {
		return err
	}
	if identity.DistinctID != "" {
		return a.PeopleSet(ctx, []*PeopleProperties{NewPeopleProperties(identity.DistinctID, set)})
	}
	return a.groupSet(ctx, userIDGroupKey, userID, set, companyID, nil)
}

// PeopleSetOnceByIdentity sets properties on the user profile for the given identity only if they
// are not already set. See PeopleSetByIdentity for how the identity is resolved.
func (a *ApiClient) PeopleSetOnceByIdentity(ctx context.Context, identity MixpanelIdentity, setOnce map[string]any) error {
	userID, companyID, err := a.resolveProfile(identity)
	if err != nil {
		return err
	}
	if identity.DistinctID != "" {
		return a.PeopleSetOnce(ctx, []*PeopleProperties{NewPeopleProperties(identity.DistinctID, setOnce)})
	}
	return a.groupSetOnce(ctx, userIDGroupKey, userID, setOnce, companyID, nil)
}

// PeopleUnionPropertyByIdentity merges values into list properties on the user profile for the
// given identity, ignoring values already present. See PeopleSetByIdentity for how the identity
// is resolved.
func (a *ApiClient) PeopleUnionPropertyByIdentity(ctx context.Context, identity MixpanelIdentity, union map[string]any) error {
	userID, companyID, err := a.resolveProfile(identity)
	if err != nil {
		return err
	}
	if identity.DistinctID != "" {
		return a.PeopleUnionProperty(ctx, identity.DistinctID, union)
	}
	return a.groupUnionListProperty(ctx, userIDGroupKey, userID, union, companyID, nil)
}

// PeopleRemoveListPropertyByIdentity removes values from list properties on the user profile for
// the given identity. See PeopleSetByIdentity for how the identity is resolved.
func (a *ApiClient) PeopleRemoveListPropertyByIdentity(ctx context.Context, identity MixpanelIdentity, remove map[string]any) error {
	userID, companyID, err := a.resolveProfile(identity)
	if err != nil {
		return err
	}
	if identity.DistinctID != "" {
		return a.PeopleRemoveListProperty(ctx, identity.DistinctID, remove)
	}
	return a.groupRemoveListProperty(ctx, userIDGroupKey, userID, remove, companyID, nil)
}

// PeopleDeletePropertyByIdentity removes properties from the user profile for the given identity.
// See PeopleSetByIdentity for how the identity is resolved.
func (a *ApiClient) PeopleDeletePropertyByIdentity(ctx context.Context, identity MixpanelIdentity, unset []string) error {
	userID, companyID, err := a.resolveProfile(identity)
	if err != nil {
		return err
	}
	if identity.DistinctID != "" {
		return a.PeopleDeleteProperty(ctx, identity.DistinctID, unset)
	}
	return a.groupDeleteProperty(ctx, userIDGroupKey, userID, unset, companyID, nil)
}

// PeopleDeleteProfileByIdentity deletes the user profile for the given identity. An identity with
// a DistinctID is the same as PeopleDeleteProfile with ignoreAlias false. See PeopleSetByIdentity
// for how the identity is resolved.
func (a *ApiClient) PeopleDeleteProfileByIdentity(ctx context.Context, identity MixpanelIdentity) error {
	userID, companyID, err := a.resolveProfile(identity)
	if err != nil {
		return err
	}
	if identity.DistinctID != "" {
		return a.PeopleDeleteProfile(ctx, identity.DistinctID, false)
	}
	return a.groupDelete(ctx, userIDGroupKey, userID, companyID, nil)
}

// requireIdentityMatchesProject checks the identity against the client's mode. Hierarchical groups
// is a project setting, and ingestion accepts the keys on any project but ignores them, so a
// mismatch would be silently mis-attributed.
func (a *ApiClient) requireIdentityMatchesProject(identity MixpanelIdentity) error {
	if identity.isEmpty() {
		return fmt.Errorf("%w: an identity needs at least one of DistinctID, UserID or CompanyID", ErrInvalidIdentity)
	}
	if isBlank(identity.UserID) || isBlank(identity.CompanyID) {
		return fmt.Errorf("%w: %s has a UserID or CompanyID that is only whitespace (UserID %q, CompanyID %q). "+
			"Nothing sent", ErrInvalidIdentity, identity, identity.UserID, identity.CompanyID)
	}
	if identity.IsHierarchical() && !a.hierarchicalGroups {
		return fmt.Errorf("%w: %s requires a hierarchical groups client: mixpanel.NewApiClient(token, mixpanel.HierarchicalGroups())",
			ErrInvalidIdentity, identity)
	}
	if a.hierarchicalGroups {
		if err := requireNoPipe("user", identity.UserID, identity.String()); err != nil {
			return err
		}
		if err := requireNoPipe("company", identity.CompanyID, identity.String()); err != nil {
			return err
		}
	}
	return a.requireIdentityDistinctIDAgrees(identity)
}

// requireIdentityDistinctIDAgrees refuses, on a hierarchical groups client, an identity whose
// DistinctID has the form $company:{company}|$user:{user} but names a company or user that differs
// from the identity's own CompanyID or UserID. Events resolve such an identity by UserID and
// CompanyID while profile updates would follow the DistinctID, so neither is chosen. An identity
// with only a DistinctID, or only a UserID or CompanyID, is unchanged.
func (a *ApiClient) requireIdentityDistinctIDAgrees(identity MixpanelIdentity) error {
	if !a.hierarchicalGroups || (identity.UserID == "" && identity.CompanyID == "") {
		return nil
	}
	userID, companyID, ok := parseCombinedDistinctID(identity.DistinctID)
	if !ok {
		return nil
	}
	if err := requireNonBlankCombined(identity.DistinctID, userID, companyID); err != nil {
		return err
	}
	return requireCombinedAgrees(identity.DistinctID, userID, companyID,
		idClaim{"company_id", optionalID(identity.CompanyID)}, idClaim{"user_id", optionalID(identity.UserID)})
}

// idClaim is a value given for one part of a combined distinct id, and what an error calls it. A
// nil value is not compared.
type idClaim struct {
	field string
	value any
}

func optionalID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

// requireCombinedAgrees refuses a combined distinct id whose company or user differs from the
// value claimed for it. Values are compared in their string form, so 42 matches "42".
func requireCombinedAgrees(distinctID, userID, companyID string, company, user idClaim) error {
	for _, part := range []struct {
		name, want string
		claim      idClaim
	}{
		{"company", companyID, company},
		{"user", userID, user},
	} {
		if part.claim.value == nil {
			continue
		}
		if got := idString(part.claim.value); got != part.want {
			return fmt.Errorf("%w: distinct_id %s names %s %s, but %s is %s. Nothing sent",
				ErrInvalidIdentity, distinctID, part.name, part.want, part.claim.field, got)
		}
	}
	return nil
}

// resolveProfile validates an identity for a user profile update. When the identity has a
// DistinctID the caller sends the update through the distinct id People method, which resolves it
// for the client's mode; otherwise it returns the user and company of the $user_id group profile.
func (a *ApiClient) resolveProfile(identity MixpanelIdentity) (userID, companyID string, err error) {
	if err := a.requireIdentityMatchesProject(identity); err != nil {
		return "", "", err
	}
	if identity.DistinctID != "" {
		return "", "", nil
	}
	if !a.hierarchicalGroups {
		return "", "", fmt.Errorf("%w: %s cannot identify a profile on this project. User profiles are addressed "+
			"by distinct id unless the project uses hierarchical groups; set DistinctID", ErrInvalidIdentity, identity)
	}
	if identity.UserID == "" {
		return "", "", fmt.Errorf("%w: user profile updates require a UserID, and %s has none. "+
			"Use GroupSetWithModifiers(ctx, \"$company_id\", companyID, properties, map[string]any{\"$company_id\": companyID}) to update the company's profile",
			ErrInvalidIdentity, identity)
	}
	if identity.CompanyID == "" {
		// Events accept a user without a company, but a user profile is a group profile within one.
		return "", "", fmt.Errorf("%w: user profile updates on a hierarchical groups project need the identity's "+
			"CompanyID, and %s has none", ErrCompanyRequired, identity)
	}
	return identity.UserID, identity.CompanyID, nil
}

// parseCombinedDistinctID splits a distinct id of the form $company:{company}|$user:{user} into its
// user and company. The company ends at the first |$user:. ok is false when the distinct id does
// not have that form. A part that is empty or made only of whitespace is returned as is;
// requireNonBlankCombined refuses it.
func parseCombinedDistinctID(distinctID string) (userID, companyID string, ok bool) {
	companyID, userID, ok = combinedid.Parse(distinctID)
	return userID, companyID, ok
}

// hierarchicalProfile returns the user and company of the $user_id group profile that a distinct
// id names on a hierarchical groups client. User profiles on these projects are /groups profiles,
// so only a distinct id of the form $company:{company}|$user:{user} can name one.
func (a *ApiClient) hierarchicalProfile(distinctID string) (userID, companyID string, err error) {
	userID, companyID, ok := parseCombinedDistinctID(distinctID)
	if !ok {
		return "", "", fmt.Errorf("%w: user profile updates on hierarchical groups projects need a user and a company, "+
			"and distinct id %q does not name both. Pass MixpanelIdentity{UserID: userID, CompanyID: companyID} to a "+
			"ByIdentity method, or a distinct id of the form $company:{company}|$user:{user}. Nothing sent",
			ErrInvalidIdentity, distinctID)
	}
	if err := requireNonBlankCombined(distinctID, userID, companyID); err != nil {
		return "", "", err
	}
	return userID, companyID, nil
}

// requireNonBlankCombined refuses a combined distinct id whose user or company is empty or only
// whitespace, which Mixpanel would otherwise store as a separate, junk user, or contains |, which
// makes the combined id ambiguous.
func requireNonBlankCombined(distinctID, userID, companyID string) error {
	for _, part := range []struct{ name, id string }{{"company", companyID}, {"user", userID}} {
		if strings.TrimSpace(part.id) == "" {
			return fmt.Errorf("%w: distinct_id %q names a %s that is empty or only whitespace. Nothing sent",
				ErrInvalidIdentity, distinctID, part.name)
		}
		if err := requireNoPipe(part.name, part.id, "distinct_id "+strconv.Quote(distinctID)); err != nil {
			return err
		}
	}
	return nil
}

// requireNoPipe refuses a hierarchical groups user or company id containing |. Mixpanel joins the
// two into the distinct id $company:{company}|$user:{user}, which such an id makes ambiguous.
// Callers check this only on hierarchical groups paths.
func requireNoPipe(name, id, described string) error {
	if strings.Contains(id, "|") {
		return fmt.Errorf("%w: %s has a %s id containing |, %q, which hierarchical groups projects do not "+
			"support in user or company ids. Nothing sent", ErrInvalidIdentity, described, name, id)
	}
	return nil
}

// requireConsistentEvents refuses, on a hierarchical groups client, an event whose distinct_id has
// the form $company:{company}|$user:{user} but whose $company_id or $user_id property names another
// company or user, or whose company or user is empty or only whitespace. Mixpanel would resolve
// such an event by the property and silently drop the user. Other distinct ids are sent as given.
func (a *ApiClient) requireConsistentEvents(events []*Event) error {
	if !a.hierarchicalGroups {
		return nil
	}
	for _, event := range events {
		if event == nil {
			continue
		}
		distinctID, isString := event.Properties[propertyDistinctID].(string)
		if !isString {
			continue
		}
		userID, companyID, ok := parseCombinedDistinctID(distinctID)
		if !ok {
			continue
		}
		if err := requireNonBlankCombined(distinctID, userID, companyID); err != nil {
			return err
		}
		if err := requireCombinedAgrees(distinctID, userID, companyID,
			idClaim{propertyCompanyID, event.Properties[propertyCompanyID]},
			idClaim{propertyUserID, event.Properties[propertyUserID]}); err != nil {
			return err
		}
	}
	return nil
}

// idString returns the string form of an id property value, as Mixpanel stores it. Integral
// floats, such as numbers decoded from JSON, have no exponent or fraction.
func idString(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case json.Number:
		return v.String()
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 32)
	default:
		return fmt.Sprint(v)
	}
}

// isBlank reports whether id is non-empty and made only of whitespace. An empty id keeps its own
// handling.
func isBlank(id string) bool {
	return id != "" && strings.TrimSpace(id) == ""
}

// nonOperationModifiers are the $-prefixed top-level keys of a /groups message that are not
// operations.
var nonOperationModifiers = []string{"$token", "$distinct_id", "$group_key", "$group_id", propertyCompanyID, "$time",
	"$ip", "$ignore_time", "$ignore_alias", "$mp_metadata", "$latitude", "$longitude"}

// groupModifiers returns a copy of the modifiers given to a group profile update, or nil when there
// are none. Modifiers are extra top-level keys of the /groups message. A client without
// hierarchical groups sends them as given.
//
// A hierarchical groups client requires a $company_id modifier, a string or an integer that is sent
// as a string, and returns ErrCompanyRequired without one. It returns ErrInvalidIdentity for a
// $company_id that is only whitespace or contains |, for a $company_id group whose id differs from
// it (Mixpanel applies such an update to the top-level $company_id, so it would change that
// company's profile instead), and for a $token, $group_key or $group_id modifier that differs from
// the call's. It returns ErrUnsupportedHierarchicalOperation for a $distinct_id or $ignore_alias
// modifier, which /groups rejects, and for an operation /groups lacks.
func (a *ApiClient) groupModifiers(groupKey, groupID string, modifiers map[string]any) (map[string]any, error) {
	var merged map[string]any
	if len(modifiers) > 0 {
		merged = make(map[string]any, len(modifiers))
		for key, value := range modifiers {
			merged[key] = value
		}
	}
	if !a.hierarchicalGroups {
		return merged, nil
	}

	keys := make([]string, 0, len(merged))
	for key := range merged {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key == "$distinct_id" || key == "$ignore_alias" {
			return nil, fmt.Errorf("%w: a %s modifier is not supported on hierarchical groups profile updates, "+
				"which /groups rejects. Nothing sent", ErrUnsupportedHierarchicalOperation, key)
		}
		if strings.HasPrefix(key, "$") && !containsString(groupOperations, key) && !containsString(nonOperationModifiers, key) {
			return nil, fmt.Errorf("%w: %s is not supported for group profiles on hierarchical groups projects. "+
				"Supported operations are [%s]. Nothing sent",
				ErrUnsupportedHierarchicalOperation, key, strings.Join(groupOperations, ", "))
		}
	}
	for _, expected := range []struct{ key, value string }{{"$token", a.token}, {"$group_key", groupKey}, {"$group_id", groupID}} {
		if value, ok := merged[expected.key]; ok && value != any(expected.value) {
			return nil, fmt.Errorf("%w: %s modifier %v does not match the call's %s %s, and would send the update "+
				"to a different profile. Nothing sent", ErrInvalidIdentity, expected.key, value, expected.key, expected.value)
		}
	}

	company := merged[propertyCompanyID]
	if company == nil || company == "" {
		return nil, fmt.Errorf("%w: group profile updates for hierarchical groups projects require a company. "+
			"Pass it as a $company_id modifier, map[string]any{\"$company_id\": companyID}, to the "+
			"WithModifiers form of the call, such as GroupSetWithModifiers. "+
			"Nothing sent for group %s=%s", ErrCompanyRequired, groupKey, groupID)
	}
	switch company.(type) {
	case string, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
	default:
		return nil, fmt.Errorf("%w: the $company_id modifier must be a string or an integer, not %T %v. Nothing sent",
			ErrInvalidIdentity, company, company)
	}
	companyID := idString(company)
	if isBlank(companyID) {
		return nil, fmt.Errorf("%w: the $company_id modifier %q is only whitespace. Nothing sent",
			ErrInvalidIdentity, companyID)
	}
	if err := requireNoPipe("company", companyID, "the $company_id modifier"); err != nil {
		return nil, err
	}
	if groupKey == propertyCompanyID && groupID != companyID {
		return nil, fmt.Errorf("%w: group $company_id=%s does not match company %s. A company profile is updated "+
			"by naming the company as the group id and as the $company_id modifier. Nothing sent",
			ErrInvalidIdentity, groupID, companyID)
	}
	// Mixpanel reads $company_id only as a string.
	merged[propertyCompanyID] = companyID
	return merged, nil
}

func containsString(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

// withModifiers returns a one-message /groups payload with the modifiers set as its top-level keys,
// or the payload itself when there are none.
func withModifiers(payload any, modifiers map[string]any) (any, error) {
	if len(modifiers) == 0 {
		return payload, nil
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("failed to create request body: %w", err)
	}
	var messages []map[string]any
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.UseNumber()
	if err := decoder.Decode(&messages); err != nil {
		return nil, fmt.Errorf("failed to create request body: %w", err)
	}
	for _, message := range messages {
		for key, value := range modifiers {
			message[key] = value
		}
	}
	return messages, nil
}

// doGroupRequest sends a one-message /groups payload with the modifiers as its top-level keys.
func (a *ApiClient) doGroupRequest(ctx context.Context, payload any, modifiers map[string]any, u string) error {
	body, err := withModifiers(payload, modifiers)
	if err != nil {
		return err
	}
	return a.doPeopleRequest(ctx, body, u)
}

// refuseHierarchicalOperation refuses, on a hierarchical groups client, a people operation that
// /groups does not support. A hierarchical groups user profile is a group profile, so $add and
// $append have no valid path at all.
func (a *ApiClient) refuseHierarchicalOperation(operation string) error {
	if !a.hierarchicalGroups {
		return nil
	}
	return fmt.Errorf("%w: %s is not supported for hierarchical groups projects, whose user profiles are group "+
		"profiles keyed by $user_id. Supported operations are [%s], so PeopleIncrement and PeopleAppendListProperty "+
		"have no hierarchical groups equivalent", ErrUnsupportedHierarchicalOperation, operation, strings.Join(groupOperations, ", "))
}
