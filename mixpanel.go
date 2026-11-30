package mixpanel

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"time"

	"github.com/mixpanel/mixpanel-go/v2/flags"
)

const (
	version = "v2.0.0"

	usEndpoint     = "https://api.mixpanel.com"
	usDataEndpoint = "https://data.mixpanel.com"

	euEndpoint     = "https://api-eu.mixpanel.com"
	euDataEndpoint = "https://data-eu.mixpanel.com"

	inEndpoint     = "https://api-in.mixpanel.com"
	inDataEndpoint = "https://data-in.mixpanel.com"

	EmptyDistinctID = ""

	propertyToken      = "token"
	propertyDistinctID = "distinct_id"

	propertyIP         = "ip"
	propertyInsertID   = "$insert_id"
	propertyTime       = "time"
	propertyMpLib      = "mp_lib"
	goLib              = "go"
	propertyLibVersion = "$lib_version"

	acceptHeader               = "Accept"
	acceptPlainTextHeader      = "text/plain"
	acceptJsonHeader           = "application/json"
	contentEncodingHeader      = "Content-Encoding"
	contentTypeHeader          = "Content-Type"
	contentTypeApplicationJson = "application/json"
	contentTypeApplicationForm = "application/x-www-form-urlencoded"
)

type Ingestion interface {
	// Events
	Track(ctx context.Context, events []*Event) error
	Import(ctx context.Context, events []*Event, options ImportOptions) (*ImportSuccess, error)

	// People
	PeopleSet(ctx context.Context, people []*PeopleProperties) error
	PeopleSetOnce(ctx context.Context, people []*PeopleProperties) error
	PeopleIncrement(ctx context.Context, distinctID string, add map[string]int) error
	PeopleUnionProperty(ctx context.Context, distinctID string, union map[string]any) error
	PeopleAppendListProperty(ctx context.Context, distinctID string, append map[string]any) error
	PeopleRemoveListProperty(ctx context.Context, distinctID string, remove map[string]any) error
	PeopleDeleteProperty(ctx context.Context, distinctID string, unset []string) error
	PeopleDeleteProfile(ctx context.Context, distinctID string, ignoreAlias bool) error

	// Groups
	GroupSet(ctx context.Context, groupKey, groupID string, set map[string]any, modifiers ...map[string]any) error
	GroupSetOnce(ctx context.Context, groupKey, groupID string, set map[string]any, modifiers ...map[string]any) error
	GroupDeleteProperty(ctx context.Context, groupKey, groupID string, unset []string, modifiers ...map[string]any) error
	GroupRemoveListProperty(ctx context.Context, groupKey, groupID string, remove map[string]any, modifiers ...map[string]any) error
	GroupUnionListProperty(ctx context.Context, groupKey, groupID string, union map[string]any, modifiers ...map[string]any) error
	GroupDelete(ctx context.Context, groupKey, groupID string, modifiers ...map[string]any) error
}

var _ Ingestion = (*ApiClient)(nil)

type Export interface {
	Export(ctx context.Context, fromDate, toDate time.Time, limit int, event, where string) ([]*Event, error)
}

var _ Export = (*ApiClient)(nil)

type Identity interface {
	Alias(ctx context.Context, distinctID, aliasID string) error
	Merge(ctx context.Context, distinctID1, distinctID2 string) error
}

var _ Identity = (*ApiClient)(nil)

// Api is all the API's in the Mixpanel docs
// https://developer.mixpanel.com/reference/overview
type Api interface {
	Ingestion
	Export
	Identity
}

type serviceAccount struct {
	Username string
	Secret   string
}

type ApiClient struct {
	client       *http.Client
	apiEndpoint  string
	dataEndpoint string

	projectID int
	token     string

	serviceAccount *serviceAccount
	debugHttpCall  *debugHttpCalls

	// hierarchicalGroups is fixed at construction by the HierarchicalGroups option.
	hierarchicalGroups bool

	// Feature flags providers
	LocalFlags  *flags.LocalFeatureFlagsProvider
	RemoteFlags *flags.RemoteFeatureFlagsProvider

	// How the flags providers were configured, so that HierarchicalGroups can rebuild them
	// whichever order the options are applied in. Held by pointer so ApiClient stays comparable.
	flagSetup *flagsSetup
}

// flagsSetup records how the flags providers were configured.
type flagsSetup struct {
	localConfig   flags.LocalFlagsConfig
	localTracker  flags.Tracker
	remoteConfig  flags.RemoteFlagsConfig
	remoteTracker flags.Tracker
}

// ensureFlagsSetup returns the client's flags setup, creating it if needed.
func (a *ApiClient) ensureFlagsSetup() *flagsSetup {
	if a.flagSetup == nil {
		a.flagSetup = &flagsSetup{}
	}
	return a.flagSetup
}

type Options func(mixpanel *ApiClient)

// TrackerBuilder constructs a function that can be used to send exposure events to Mixpanel in a custom manner.
type TrackerBuilder func(client *ApiClient) flags.Tracker

// HttpClient will replace the http.DefaultClient with the provided http.Client
func HttpClient(client *http.Client) Options {
	return func(mixpanel *ApiClient) {
		mixpanel.client = client
	}
}

// EuResidency sets the mixpanel client to use the eu endpoints
// Use for EU Projects
func EuResidency() Options {
	return func(mixpanel *ApiClient) {
		mixpanel.apiEndpoint = euEndpoint
		mixpanel.dataEndpoint = euDataEndpoint
	}
}

// InResidency sets the mixpanel client to use the india endpoints
// Use for India Projects
func InResidency() Options {
	return func(mixpanel *ApiClient) {
		mixpanel.apiEndpoint = inEndpoint
		mixpanel.dataEndpoint = inDataEndpoint
	}
}

// ProxyApiLocation sets the mixpanel client to use the custom location for all ingestion requests
// Example: http://locahosthost:8080
func ProxyApiLocation(proxy string) Options {
	return func(mixpanel *ApiClient) {
		mixpanel.apiEndpoint = proxy
	}
}

// ProxyDataLocation sets the mixpanel client to use the custom location for all data requests
// Example: http://locahosthost:8080
func ProxyDataLocation(proxy string) Options {
	return func(mixpanel *ApiClient) {
		mixpanel.dataEndpoint = proxy
	}
}

// ServiceAccount add a service account to the mixpanel client
// https://developer.mixpanel.com/reference/service-accounts-api
func ServiceAccount(projectID int, username, secret string) Options {
	return func(mixpanel *ApiClient) {
		mixpanel.projectID = projectID
		mixpanel.serviceAccount = &serviceAccount{
			Username: username,
			Secret:   secret,
		}
	}
}

// DebugHttpCalls streams payload information and url information for debugging purposes
func DebugHttpCalls(writer io.Writer) Options {
	return func(mixpanel *ApiClient) {
		mixpanel.debugHttpCall = &debugHttpCalls{
			writer: writer,
		}
	}
}

// DefaultFlagsExposureTracker sends the exposure event synchronously.
// To send asynchronously, wrap with a goroutine in your own TrackerBuilder.
//
// On a HierarchicalGroups client an empty distinctID sends no distinct_id; the event is then
// attributed by the $user_id and $company_id the provider put in props. On such a client an
// exposure that Track refuses or fails to send is logged and dropped.
func DefaultFlagsExposureTracker(client *ApiClient) flags.Tracker {
	return func(distinctID string, eventName string, props map[string]any) {
		event := client.NewEvent(eventName, distinctID, props)
		if distinctID == "" && client.hierarchicalGroups {
			delete(event.Properties, propertyDistinctID)
		}
		err := client.Track(context.Background(), []*Event{event})
		if err != nil && client.hierarchicalGroups {
			log.Printf("Failed to track exposure since %v; exposure dropped", err)
		}
	}
}

// WithLocalFlags configures a local feature flags provider using the DefaultFlagsExposureTracker.
func WithLocalFlags(config flags.LocalFlagsConfig) Options {
	return WithLocalFlagsAndTracker(config, DefaultFlagsExposureTracker)
}

// WithLocalFlagsAndTracker configures a local feature flags provider with a custom TrackerBuilder.
func WithLocalFlagsAndTracker(config flags.LocalFlagsConfig, builder TrackerBuilder) Options {
	return func(mixpanel *ApiClient) {
		if builder == nil {
			builder = DefaultFlagsExposureTracker
		}
		setup := mixpanel.ensureFlagsSetup()
		setup.localConfig = config
		setup.localTracker = builder(mixpanel)
		mixpanel.buildLocalFlags()
	}
}

// WithRemoteFlags configures a remote feature flags provider for the client.
// If builder is nil, DefaultFlagsExposureTracker is used.
func WithRemoteFlags(config flags.RemoteFlagsConfig, builder TrackerBuilder) Options {
	return func(mixpanel *ApiClient) {
		if builder == nil {
			builder = DefaultFlagsExposureTracker
		}
		setup := mixpanel.ensureFlagsSetup()
		setup.remoteConfig = config
		setup.remoteTracker = builder(mixpanel)
		mixpanel.buildRemoteFlags()
	}
}

// buildLocalFlags creates LocalFlags from the configured settings. The client's HierarchicalGroups
// option replaces the config's HierarchicalGroups, so the client decides for its providers.
func (a *ApiClient) buildLocalFlags() {
	setup := a.ensureFlagsSetup()
	config := setup.localConfig
	config.HierarchicalGroups = a.hierarchicalGroups
	a.LocalFlags = flags.NewLocalFeatureFlagsProvider(a.token, version, config, setup.localTracker)
}

// buildRemoteFlags creates RemoteFlags from the configured settings, like buildLocalFlags.
func (a *ApiClient) buildRemoteFlags() {
	setup := a.ensureFlagsSetup()
	config := setup.remoteConfig
	config.HierarchicalGroups = a.hierarchicalGroups
	a.RemoteFlags = flags.NewRemoteFeatureFlagsProvider(a.token, version, config, setup.remoteTracker)
}

// NewApiClient create a new mixpanel client
func NewApiClient(token string, options ...Options) *ApiClient {
	mp := &ApiClient{
		client:        http.DefaultClient,
		apiEndpoint:   usEndpoint,
		dataEndpoint:  usDataEndpoint,
		token:         token,
		debugHttpCall: &debugHttpCalls{},
	}

	for _, o := range options {
		o(mp)
	}

	return mp
}

// Event is a mixpanel event: https://help.mixpanel.com/hc/en-us/articles/360041995352-Mixpanel-Concepts-Events
type Event struct {
	Name       string         `json:"event"`
	Properties map[string]any `json:"properties"`
}

// NewEvent creates a new mixpanel event to track
func (m *ApiClient) NewEvent(name string, distinctID string, properties map[string]any) *Event {
	e := &Event{
		Name: name,
	}
	if properties == nil {
		properties = make(map[string]any)
	}

	properties[propertyToken] = m.token
	properties[propertyDistinctID] = distinctID
	properties[propertyMpLib] = goLib
	properties[propertyLibVersion] = version
	e.Properties = properties

	return e
}

func (m *ApiClient) NewEventFromJson(json map[string]any) (*Event, error) {
	name, ok := json["event"].(string)
	if !ok {
		return nil, errors.New("event name is not a string or is missing")
	}

	properties, ok := json["properties"].(map[string]any)
	if !ok {
		return nil, errors.New("event properties is not a map or is missing")
	}

	return &Event{
		Name:       name,
		Properties: properties,
	}, nil
}

// AddTime insert the time properties into the event
// https://developer.mixpanel.com/reference/import-events#propertiestime
func (e *Event) AddTime(t time.Time) {
	e.Properties[propertyTime] = t.UnixMilli()
}

// AddInsertID inserts the insert_id property into the properties
// https://developer.mixpanel.com/reference/import-events#propertiesinsert_id
func (e *Event) AddInsertID(insertID string) {
	e.Properties[propertyInsertID] = insertID
}

// AddIP if you supply a property ip with an IP address
// Mixpanel will automatically do a GeoIP lookup and replace the ip property with geographic properties (City, Country, Region). These properties can be used in our UI to segment events geographically.
// https://developer.mixpanel.com/reference/import-events#geoip-enrichment
func (e *Event) AddIP(ip net.IP) {
	if ip == nil {
		return
	}
	e.Properties[propertyIP] = ip.String()
}
