// Azure backend: azidentity's default credential chain for auth and the
// azure-sdk-for-go resource managers for browsing. The subscription is
// resolved once (--subscription / AZURE_SUBSCRIPTION_ID / first listable)
// and every service client is built against it.
package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/arm"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"
	azarmruntime "github.com/Azure/azure-sdk-for-go/sdk/azcore/arm/runtime"
	azruntime "github.com/Azure/azure-sdk-for-go/sdk/azcore/runtime"
	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/appservice/armappservice/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/compute/armcompute/v6"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/containerservice/armcontainerservice/v6"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/resources/armsubscriptions"
	"github.com/Azure/azure-sdk-for-go/sdk/resourcemanager/storage/armstorage/v2"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"
	azcontainer "github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/container"

	"clouds/cloud"
)

// Azure is the Microsoft Azure backend.
type Azure struct {
	opts    cloud.Options
	cred    azcore.TokenCredential
	initErr error

	// armOpts and blobEndpoint are nil in production (the public cloud);
	// tests point them at fake endpoints.
	armOpts      *arm.ClientOptions
	blobEndpoint func(account string) string

	mu   sync.Mutex
	sub  azureSub
	svcs map[string]any
}

// azureSub is the subscription the backend browses.
type azureSub struct {
	id, name, tenant string
}

// NewAzure creates the backend from the default Azure credential chain
// (environment variables, managed identity, az login, developer tools).
func NewAzure(opts cloud.Options) *Azure {
	cred, err := azidentity.NewDefaultAzureCredential(nil)
	return &Azure{opts: opts, cred: cred, initErr: err, svcs: map[string]any{}}
}

// ID implements Impl.
func (a *Azure) ID() string { return "azure" }

// CheckConnection resolves the credential chain and the subscription to
// browse without exposing credential values.
func (a *Azure) CheckConnection(ctx context.Context) ConnectionInfo {
	if a.initErr != nil {
		return ConnectionInfo{Provider: "azure", State: "setup", Summary: "Azure credential could not be created", Detail: azureDetail(a.initErr), Next: "Sign in with the Azure CLI (or set environment credentials), then restart Clouds to reload them.", Command: "az login"}
	}
	sub, err := a.resolveSubscription(ctx)
	if err != nil {
		var re *azcore.ResponseError
		if errors.As(err, &re) {
			// The identity signed in and Resource Manager answered "no".
			return ConnectionInfo{Provider: "azure", State: "warning", Summary: "credentials found; no subscription resolved", Detail: azureDetail(err), Next: "The identity cannot list or use a subscription. Pin one it can read with --subscription or AZURE_SUBSCRIPTION_ID, or ask for the Reader role on one.", Command: "az account list --output table"}
		}
		// Anything else means no credential in the chain produced a token.
		return ConnectionInfo{Provider: "azure", State: "setup", Summary: "credentials not found", Detail: azureDetail(err), Next: "Sign in with the Azure CLI, or set the AZURE_* service-principal variables, then restart Clouds to reload them.", Command: "az login"}
	}
	summary := "sub=" + cloud.Trunc(orDefault(sub.name, sub.id), 28)
	if sub.tenant != "" {
		summary += "  tenant=" + cloud.Trunc(sub.tenant, 12)
	}
	return ConnectionInfo{Provider: "azure", State: "ready", Summary: summary, Detail: "Azure credentials are available and the subscription was resolved. Service access is checked when you browse each service."}
}

// azureScope is the permission an ARM request asks a token for.
const azureScope = "https://management.azure.com/.default"

// errNoAzureSubscriptions reports an identity that can sign in but has no
// subscription to browse.
var errNoAzureSubscriptions = errors.New("no subscriptions are visible to this identity — pin one with --subscription or AZURE_SUBSCRIPTION_ID")

// resolveSubscription finds the subscription to browse and caches it: the
// configured id (--subscription / AZURE_SUBSCRIPTION_ID) when there is one,
// else the first one the credentials can list. A configured id is used even
// when listing is not permitted, but the credentials are still proven by
// acquiring a token, so "ready" is never reported without a working sign-in.
func (a *Azure) resolveSubscription(ctx context.Context) (azureSub, error) {
	a.mu.Lock()
	if a.sub.id != "" {
		s := a.sub
		a.mu.Unlock()
		return s, nil
	}
	a.mu.Unlock()

	sub := azureSub{id: a.pinnedSubscription()}
	if sub.id == "" {
		// Listing is itself the token request that proves the credentials.
		found, err := a.listSubscriptions(ctx, "")
		if err != nil {
			return azureSub{}, err
		}
		if found.id == "" {
			return azureSub{}, errNoAzureSubscriptions
		}
		sub = found
	} else {
		sub.name = sub.id
		if _, err := a.cred.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{azureScope}}); err != nil {
			return azureSub{}, err
		}
		// Best effort: a pinned id reads as its display name when listing is allowed.
		if found, err := a.listSubscriptions(ctx, sub.id); err == nil && found.id != "" {
			sub = found
		}
	}
	a.mu.Lock()
	a.sub = sub
	a.mu.Unlock()
	return sub, nil
}

// pinnedSubscription is the subscription id from the options or the
// environment ("" -> none).
func (a *Azure) pinnedSubscription() string {
	if a.opts.Subscription != "" {
		return a.opts.Subscription
	}
	return os.Getenv("AZURE_SUBSCRIPTION_ID")
}

// azureSubFrom maps the ARM subscription model onto the backend's own.
func azureSubFrom(s *armsubscriptions.Subscription) azureSub {
	if s == nil || s.SubscriptionID == nil {
		return azureSub{}
	}
	return azureSub{id: *s.SubscriptionID, name: str(s.DisplayName), tenant: str(s.TenantID)}
}

// listSubscriptions returns the identity's first visible subscription, or
// the one whose id is want when want is set. A zero azureSub means the
// wanted one was not among them.
func (a *Azure) listSubscriptions(ctx context.Context, want string) (azureSub, error) {
	client, err := armsubscriptions.NewClient(a.cred, a.armOpts)
	if err != nil {
		return azureSub{}, err
	}
	pager := client.NewListPager(nil)
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return azureSub{}, err
		}
		for _, s := range page.Value {
			if sub := azureSubFrom(s); sub.id != "" && (want == "" || sub.id == want) {
				return sub, nil
			}
		}
	}
	return azureSub{}, nil
}

// azureDetail tidies the identity SDK's multi-line error for the auth
// screen: tabs become indentation and the decorative rules are dropped.
func azureDetail(err error) string {
	lines := strings.Split(err.Error(), "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.TrimRight(strings.ReplaceAll(ln, "\t", "    "), " ")
		if strings.Trim(ln, "- ") == "" && strings.Contains(ln, "---") {
			continue
		}
		out = append(out, ln)
	}
	return strings.Join(out, "\n")
}

// cachedAzureClient lazily builds and caches one ARM service client.
func cachedAzureClient[T any](a *Azure, key string, build func() (T, error)) (T, error) {
	var zero T
	a.mu.Lock()
	if s, ok := a.svcs[key]; ok {
		a.mu.Unlock()
		return s.(T), nil
	}
	a.mu.Unlock()
	s, err := build()
	if err != nil {
		return zero, err
	}
	a.mu.Lock()
	a.svcs[key] = s
	a.mu.Unlock()
	return s, nil
}

// resolveClient builds a client whose constructors need the subscription id,
// caching it under key.
func resolveClient[T any](a *Azure, ctx context.Context, key string, build func(subID string) (T, error)) (T, error) {
	sub, err := a.resolveSubscription(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	return cachedAzureClient(a, key, func() (T, error) { return build(sub.id) })
}

func (a *Azure) computeClient(ctx context.Context) (*armcompute.VirtualMachinesClient, error) {
	return resolveClient(a, ctx, "compute", func(subID string) (*armcompute.VirtualMachinesClient, error) {
		return armcompute.NewVirtualMachinesClient(subID, a.cred, a.armOpts)
	})
}

func (a *Azure) storageAccountsClient(ctx context.Context) (*armstorage.AccountsClient, error) {
	return resolveClient(a, ctx, "storage-accounts", func(subID string) (*armstorage.AccountsClient, error) {
		return armstorage.NewAccountsClient(subID, a.cred, a.armOpts)
	})
}

func (a *Azure) blobContainersClient(ctx context.Context) (*armstorage.BlobContainersClient, error) {
	return resolveClient(a, ctx, "blob-containers", func(subID string) (*armstorage.BlobContainersClient, error) {
		return armstorage.NewBlobContainersClient(subID, a.cred, a.armOpts)
	})
}

func (a *Azure) aksClient(ctx context.Context) (*armcontainerservice.ManagedClustersClient, error) {
	return resolveClient(a, ctx, "aks", func(subID string) (*armcontainerservice.ManagedClustersClient, error) {
		return armcontainerservice.NewManagedClustersClient(subID, a.cred, a.armOpts)
	})
}

func (a *Azure) webAppsClient(ctx context.Context) (*armappservice.WebAppsClient, error) {
	return resolveClient(a, ctx, "webapps", func(subID string) (*armappservice.WebAppsClient, error) {
		return armappservice.NewWebAppsClient(subID, a.cred, a.armOpts)
	})
}

// Catalog implements Impl.
func (a *Azure) Catalog() cloud.Provider {
	return cloud.Provider{
		ID:   "azure",
		Name: "Microsoft Azure",
		Services: []cloud.Service{
			{ID: "vm", Name: "Virtual Machines", Alias: "vms", Fetch: a.fetchVMs},
			{ID: "storage", Name: "Storage Accounts", Alias: "sa", Fetch: a.fetchStorage},
			{ID: "aks", Name: "AKS Clusters", Fetch: a.fetchAKS},
			{ID: "webapp", Name: "Web Apps", Alias: "apps", Fetch: a.fetchWebApps},
		},
	}
}

// resourceGroup extracts the resource group segment of an ARM resource id.
func resourceGroup(id string) string {
	segs := strings.Split(strings.Trim(id, "/"), "/")
	for i, seg := range segs {
		if strings.EqualFold(seg, "resourceGroups") && i+1 < len(segs) {
			return segs[i+1]
		}
	}
	return ""
}

// portalLink builds the Azure portal deep link for an ARM resource id.
func portalLink(id string) string {
	if id == "" {
		return "https://portal.azure.com"
	}
	return "https://portal.azure.com/#resource" + id + "/overview"
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// pages drains one ARM pager into fn, capping at cloud.MaxRows rows.
func pages[T any](ctx context.Context, pager *azruntime.Pager[T], fn func(page T) error) error {
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return err
		}
		if err := fn(page); err != nil {
			return err
		}
	}
	return nil
}

// fetchVMs lists every VM in the subscription, with best-effort power
// states (one instance view per VM) so the STATE column matches the EC2 view.
func (a *Azure) fetchVMs(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	if a.initErr != nil {
		return nil, a.initErr
	}
	client, err := a.computeClient(ctx)
	if err != nil {
		return nil, err
	}
	var vms []*armcompute.VirtualMachine
	if err := pages(ctx, client.NewListAllPager(nil), func(page armcompute.VirtualMachinesClientListAllResponse) error {
		vms = append(vms, page.Value...)
		if len(vms) >= cloud.MaxRows {
			vms = vms[:cloud.MaxRows]
		}
		return nil
	}); err != nil {
		return nil, err
	}
	states := make([]string, len(vms))
	ips := make([]string, len(vms))
	cloud.ParallelRange(len(vms), 8, func(i int) {
		vm := vms[i]
		if vm.Name == nil || vm.ID == nil {
			return
		}
		rg := resourceGroup(*vm.ID)
		if rg == "" {
			return
		}
		ips[i] = a.networkInterfacePrivateIP(ctx, vmNicID(vm))
		view, err := client.InstanceView(ctx, rg, *vm.Name, nil)
		if err != nil {
			return // best effort: the row keeps "-" for STATE
		}
		states[i] = vmPowerState(view.Statuses)
	})
	out := make([]cloud.Resource, 0, len(vms))
	for i, vm := range vms {
		name, rg, loc := str(vm.Name), resourceGroup(str(vm.ID)), str(vm.Location)
		var act *cloud.Action
		switch states[i] {
		case "running":
			act = &cloud.Action{
				Verb: "stop",
				Run: func(ctx context.Context, opts cloud.Options) (string, error) {
					return a.actVM(ctx, rg, name, false)
				},
			}
		case "stopped", "deallocated":
			act = &cloud.Action{
				Verb: "start",
				Run: func(ctx context.Context, opts cloud.Options) (string, error) {
					return a.actVM(ctx, rg, name, true)
				},
			}
		}
		out = append(out, cloud.Resource{
			Kind: "azure/vm", Name: name, ID: rg, Region: loc,
			Fields: []cloud.Field{
				{Key: "STATE", Value: orDashField(states[i])},
				{Key: "SIZE", Value: vmSize(vm)},
				{Key: "PRIVATE IP", Value: orDashField(ips[i])},
				{Key: "OS", Value: vmOS(vm)},
			},
			Detail: fmt.Sprintf("resource id: %s\nlocation:  %s\nsize:      %s", str(vm.ID), loc, vmSize(vm)),
			Console: portalLink(str(vm.ID)),
			Action:  act,
		})
		if len(out) >= cloud.MaxRows {
			return out, nil
		}
	}
	return out, nil
}

// vmPowerState reads the "PowerState/…" status code out of an instance view.
func vmPowerState(statuses []*armcompute.InstanceViewStatus) string {
	for _, s := range statuses {
		if code := str(s.Code); strings.HasPrefix(code, "PowerState/") {
			return strings.TrimPrefix(code, "PowerState/")
		}
	}
	return ""
}

func vmSize(vm *armcompute.VirtualMachine) string {
	if vm.Properties != nil && vm.Properties.HardwareProfile != nil {
		return str((*string)(vm.Properties.HardwareProfile.VMSize))
	}
	return ""
}

// vmNicID is the id of the VM's primary network interface, or of its only
// one; "" when the VM object names no interface.
func vmNicID(vm *armcompute.VirtualMachine) string {
	if vm.Properties == nil || vm.Properties.NetworkProfile == nil {
		return ""
	}
	nics := vm.Properties.NetworkProfile.NetworkInterfaces
	if len(nics) == 0 {
		return ""
	}
	if len(nics) == 1 {
		return str(nics[0].ID)
	}
	for _, nic := range nics {
		if nic.Properties != nil && nic.Properties.Primary != nil && *nic.Properties.Primary {
			return str(nic.ID)
		}
	}
	return str(nics[0].ID)
}

// azureManagement is ARM's public-cloud endpoint (sovereign clouds override
// it through the client options).
const azureManagement = "https://management.azure.com"

// armPipeline is the request pipeline for the few reads that have no
// generated client here, built the same way the SDK builds its own.
func (a *Azure) armPipeline() (azruntime.Pipeline, error) {
	return cachedAzureClient(a, "arm-pipeline", func() (azruntime.Pipeline, error) {
		options := a.armOpts
		if options == nil {
			options = &arm.ClientOptions{}
		}
		return azarmruntime.NewPipeline("clouds", "0.1.0", a.cred, azruntime.PipelineOptions{}, options)
	})
}

// networkInterfacePrivateIP reads the first private address of a network
// interface. A VM object carries only its interfaces' ids, so this is one
// extra ARM request per VM — best effort, like the instance view: "" when
// the interface cannot be read.
func (a *Azure) networkInterfacePrivateIP(ctx context.Context, nicID string) string {
	if nicID == "" {
		return ""
	}
	pl, err := a.armPipeline()
	if err != nil {
		return ""
	}
	req, err := azruntime.NewRequest(ctx, http.MethodGet, azruntime.JoinPaths(azureManagement, nicID))
	if err != nil {
		return ""
	}
	q := req.Raw().URL.Query()
	q.Set("api-version", "2023-11-01")
	req.Raw().URL.RawQuery = q.Encode()
	resp, err := pl.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if !azruntime.HasStatusCode(resp, http.StatusOK) {
		return ""
	}
	var nic struct {
		Properties struct {
			IPConfigurations []struct {
				Properties struct {
					PrivateIPAddress string `json:"privateIPAddress"`
				} `json:"properties"`
			} `json:"ipConfigurations"`
		} `json:"properties"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&nic); err != nil {
		return ""
	}
	for _, ip := range nic.Properties.IPConfigurations {
		if ip.Properties.PrivateIPAddress != "" {
			return ip.Properties.PrivateIPAddress
		}
	}
	return ""
}

func vmOS(vm *armcompute.VirtualMachine) string {
	if vm.Properties != nil && vm.Properties.StorageProfile != nil && vm.Properties.StorageProfile.OSDisk != nil {
		return str((*string)(vm.Properties.StorageProfile.OSDisk.OSType))
	}
	return ""
}

func boolv(p *bool) bool { return p != nil && *p }

func orDashField(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// armError translates an ARM failure into the reason a request could not
// be done, the way ssmStartError does for sessions.
func armError(err error, verb string) error {
	var re *azcore.ResponseError
	if errors.As(err, &re) {
		switch re.StatusCode {
		case http.StatusForbidden:
			return fmt.Errorf("Azure identity is not allowed to %s — it needs a role such as Contributor on this resource (missing: %s)", verb, re.ErrorCode)
		case http.StatusNotFound:
			return fmt.Errorf("resource no longer exists — refresh (r)")
		case http.StatusConflict:
			return fmt.Errorf("Azure rejected the request because the resource is busy or changed — wait a moment, refresh (r) and retry")
		}
	}
	return err
}

// actVM starts or deallocates one VM. The long-running operation is kicked
// off and its poller is intentionally not awaited: Azure keeps the operation
// running server-side, and the status line tells the user to refresh.
func (a *Azure) actVM(ctx context.Context, rg, name string, start bool) (string, error) {
	client, err := a.computeClient(ctx)
	if err != nil {
		return "", err
	}
	verb := "stop (deallocate)"
	if start {
		verb = "start"
		if _, err := client.BeginStart(ctx, rg, name, nil); err != nil {
			return "", armError(err, "start this virtual machine")
		}
	} else {
		if _, err := client.BeginDeallocate(ctx, rg, name, nil); err != nil {
			return "", armError(err, "deallocate this virtual machine")
		}
	}
	return fmt.Sprintf("%s accepted for %s — the operation runs server-side; refresh (r) shortly to see the new state", verb, name), nil
}

// fetchStorage lists the subscription's storage accounts; each drills into
// its blob containers, then into blobs (folder-by-folder, downloadable).
func (a *Azure) fetchStorage(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	if a.initErr != nil {
		return nil, a.initErr
	}
	client, err := a.storageAccountsClient(ctx)
	if err != nil {
		return nil, err
	}
	var out []cloud.Resource
	if err := pages(ctx, client.NewListPager(nil), func(page armstorage.AccountsClientListResponse) error {
		for _, acc := range page.Value {
			if len(out) >= cloud.MaxRows {
				return nil
			}
			name, rg, loc := str(acc.Name), resourceGroup(str(acc.ID)), str(acc.Location)
			kind := ""
			if acc.Kind != nil {
				kind = string(*acc.Kind)
			}
			sku := ""
			if acc.SKU != nil && acc.SKU.Name != nil {
				sku = string(*acc.SKU.Name)
			}
			status := ""
			if acc.Properties != nil {
				status = string(orDefaultStatus(acc.Properties.ProvisioningState))
			}
			accID := str(acc.ID)
			out = append(out, cloud.Resource{
				Kind: "azure/storage-account", Name: name, ID: rg, Region: loc,
				Fields: []cloud.Field{
					{Key: "STATUS", Value: orDashField(status)},
					{Key: "KIND", Value: orDashField(kind)},
					{Key: "SKU", Value: orDashField(sku)},
				},
				Detail:  fmt.Sprintf("resource id: %s\nkind:       %s\nsku:        %s", accID, kind, sku),
				Console: portalLink(accID),
				Sub: func(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
					return a.blobContainers(ctx, rg, name, accID)
				},
			})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

func orDefaultStatus(p *armstorage.ProvisioningState) armstorage.ProvisioningState {
	if p == nil {
		return ""
	}
	return *p
}

// blobContainers lists one account's blob containers. accID is the
// account's ARM id, reused for the console links.
func (a *Azure) blobContainers(ctx context.Context, rg, account, accID string) ([]cloud.Resource, error) {
	client, err := a.blobContainersClient(ctx)
	if err != nil {
		return nil, err
	}
	var out []cloud.Resource
	pager := client.NewListPager(rg, account, nil)
	if err := pages(ctx, pager, func(page armstorage.BlobContainersClientListResponse) error {
		for _, c := range page.Value {
			if len(out) >= cloud.MaxRows {
				return nil
			}
			name := str(c.Name)
			pub := "private"
			if c.Properties != nil && c.Properties.PublicAccess != nil && *c.Properties.PublicAccess != armstorage.PublicAccessNone {
				pub = string(*c.Properties.PublicAccess)
			}
			container := name
			out = append(out, cloud.Resource{
				Kind: "azure/container", Name: name, ID: name,
				Fields: []cloud.Field{
					{Key: "ACCESS", Value: pub},
				},
				Detail:  fmt.Sprintf("account:   %s\ncontainer: %s", account, name),
				Console: portalLink(accID),
				Sub: func(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
					return a.blobList(ctx, account, container, "")
				},
			})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// blobContainerClient builds the OAuth data-plane client for one account's
// container API. Listing needs the "Storage Blob Data Reader" (or
// Contributor) role on the account for the signed-in identity.
func (a *Azure) blobContainerClient(account string) (*azcontainer.Client, error) {
	url := fmt.Sprintf("https://%s.blob.core.windows.net/", account)
	if a.blobEndpoint != nil {
		url = a.blobEndpoint(account)
	}
	var opts *azcontainer.ClientOptions
	if a.armOpts != nil {
		opts = &azcontainer.ClientOptions{ClientOptions: a.armOpts.ClientOptions}
	}
	return azcontainer.NewClient(url, a.cred, opts)
}

// blobList lists one container level with a "/" delimiter, so prefixes act
// like S3's CommonPrefixes; blob rows stream to disk on `g`.
func (a *Azure) blobList(ctx context.Context, account, container, prefix string) ([]cloud.Resource, error) {
	client, err := a.blobContainerClient(account)
	if err != nil {
		return nil, err
	}
	var out []cloud.Resource
	delimiter := "/"
	pager := client.NewListBlobsHierarchyPager(delimiter, &azcontainer.ListBlobsHierarchyOptions{
		Prefix: &prefix,
	})
	for pager.More() && len(out) < cloud.MaxRows {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, azureBlobError(err)
		}
		seg := page.Segment
		if seg == nil {
			continue
		}
		for _, bp := range seg.BlobPrefixes {
			if len(out) >= cloud.MaxRows {
				break
			}
			child := str(bp.Name)
			if child == "" {
				continue
			}
			name := strings.TrimPrefix(child, prefix)
			out = append(out, cloud.Resource{
				Kind: "azure/blob", Name: name, ID: "0 B",
				Fields:  []cloud.Field{{Key: "STORAGE", Value: "-"}, {Key: "MODIFIED", Value: "-"}},
				Detail:  fmt.Sprintf("account:   %s\ncontainer: %s\nprefix:    %s", account, container, child),
				Sub: func(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
					return a.blobList(ctx, account, container, child)
				},
			})
		}
		for _, b := range seg.BlobItems {
			if len(out) >= cloud.MaxRows {
				break
			}
			key := str(b.Name)
			if key == "" || strings.HasSuffix(key, "/") {
				continue
			}
			size, modified, tier := blobInfo(b)
			name := strings.TrimPrefix(key, prefix)
			out = append(out, cloud.Resource{
				Kind: "azure/blob", Name: name, ID: cloud.HumanSize(size),
				Fields: []cloud.Field{
					{Key: "STORAGE", Value: orDashField(tier)},
					{Key: "MODIFIED", Value: cloud.Ago(modified)},
				},
				Detail: fmt.Sprintf("account:   %s\ncontainer: %s\nkey:       %s\nsize:      %s\nmodified:  %s",
					account, container, key, cloud.HumanSize(size), cloud.FmtTS(modified)),
				Download: a.makeBlobDownload(account, container, key),
			})
		}
	}
	return out, nil
}

// blobInfo pulls size, modified time and access tier from a list item.
func blobInfo(b *azcontainer.BlobItem) (size int64, modified time.Time, tier string) {
	if b.Properties == nil {
		return 0, time.Time{}, ""
	}
	if b.Properties.ContentLength != nil {
		size = *b.Properties.ContentLength
	}
	if b.Properties.LastModified != nil {
		modified = *b.Properties.LastModified
	}
	if b.Properties.AccessTier != nil {
		tier = string(*b.Properties.AccessTier)
	}
	return size, modified, tier
}

// azureBlobError translates data-plane failures into the reason the listing
// cannot succeed — usually a missing data-role assignment, not a bug.
func azureBlobError(err error) error {
	var re *azcore.ResponseError
	if errors.As(err, &re) && (re.StatusCode == http.StatusUnauthorized || re.StatusCode == http.StatusForbidden) {
		return fmt.Errorf("access denied listing blobs (%s) — the signed-in identity needs the Storage Blob Data Reader role on this account", re.ErrorCode)
	}
	return err
}

// makeBlobDownload streams one blob to the download folder via DownloadFile
// (chunked, so large blobs never sit fully in memory).
func (a *Azure) makeBlobDownload(account, container, key string) *cloud.Download {
	return &cloud.Download{
		Label: "azure blob",
		Run: func(ctx context.Context, opts cloud.Options, progress func(string)) (string, error) {
			url := fmt.Sprintf("https://%s.blob.core.windows.net/", account)
			if a.blobEndpoint != nil {
				url = a.blobEndpoint(account)
			}
			var bopts *azblob.ClientOptions
			if a.armOpts != nil {
				bopts = &azblob.ClientOptions{ClientOptions: a.armOpts.ClientOptions}
			}
			client, err := azblob.NewClient(url, a.cred, bopts)
			if err != nil {
				return "", err
			}
			target := cloud.SafePath(opts.DownloadDir, account, key)
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return "", err
			}
			f, err := os.Create(target)
			if err != nil {
				return "", err
			}
			defer f.Close()
			progress(fmt.Sprintf("downloading  %s", cloud.Trunc(key, 44)))
			if _, err := client.DownloadFile(ctx, container, key, f, nil); err != nil {
				return "", azureBlobError(err)
			}
			return target, nil
		},
	}
}

// fetchAKS lists the subscription's managed Kubernetes clusters.
func (a *Azure) fetchAKS(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	if a.initErr != nil {
		return nil, a.initErr
	}
	client, err := a.aksClient(ctx)
	if err != nil {
		return nil, err
	}
	var out []cloud.Resource
	if err := pages(ctx, client.NewListPager(nil), func(page armcontainerservice.ManagedClustersClientListResponse) error {
		for _, c := range page.Value {
			if len(out) >= cloud.MaxRows {
				return nil
			}
			name, rg, loc := str(c.Name), resourceGroup(str(c.ID)), str(c.Location)
			state, version, nodes := "", "", "-"
			if c.Properties != nil {
				state = str(c.Properties.ProvisioningState)
				version = str(c.Properties.KubernetesVersion)
				total := 0
				known := false
				for _, pool := range c.Properties.AgentPoolProfiles {
					if pool != nil && pool.Count != nil {
						total += int(*pool.Count)
						known = true
					}
				}
				if known {
					nodes = fmt.Sprintf("%d", total)
				}
			}
			out = append(out, cloud.Resource{
				Kind: "azure/aks-cluster", Name: name, ID: rg, Region: loc,
				Fields: []cloud.Field{
					{Key: "STATUS", Value: orDashField(state)},
					{Key: "VERSION", Value: orDashField(version)},
					{Key: "NODES", Value: nodes},
				},
				Detail:  fmt.Sprintf("resource id: %s", str(c.ID)),
				Console: portalLink(str(c.ID)),
			})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}

// fetchWebApps lists the subscription's web apps and function apps; `a`
// restarts one (a synchronous API call, no rollout to watch).
func (a *Azure) fetchWebApps(ctx context.Context, opts cloud.Options) ([]cloud.Resource, error) {
	if a.initErr != nil {
		return nil, a.initErr
	}
	client, err := a.webAppsClient(ctx)
	if err != nil {
		return nil, err
	}
	var out []cloud.Resource
	if err := pages(ctx, client.NewListPager(nil), func(page armappservice.WebAppsClientListResponse) error {
		for _, s := range page.Value {
			if len(out) >= cloud.MaxRows {
				return nil
			}
			name, rg := str(s.Name), resourceGroup(str(s.ID))
			kind := orDashField(str(s.Kind))
			state, host := "-", "-"
			if s.Properties != nil {
				state = orDashField(str(s.Properties.State))
				host = orDashField(str(s.Properties.DefaultHostName))
			}
			out = append(out, cloud.Resource{
				Kind: "azure/web-app", Name: name, ID: rg, Region: str(s.Location),
				Fields: []cloud.Field{
					{Key: "STATE", Value: state},
					{Key: "KIND", Value: kind},
					{Key: "HOSTNAME", Value: cloud.Trunc(host, 40)},
				},
				Detail: fmt.Sprintf("resource id: %s\nkind:        %s", str(s.ID), str(s.Kind)),
				Console: portalLink(str(s.ID)),
				Action: &cloud.Action{
					Verb: "restart",
					Run: func(ctx context.Context, opts cloud.Options) (string, error) {
						if _, err := client.Restart(ctx, rg, name, nil); err != nil {
							return "", armError(err, "restart this app")
						}
						return fmt.Sprintf("restart accepted for %s — refresh (r) shortly to see the new state", name), nil
					},
				},
			})
		}
		return nil
	}); err != nil {
		return nil, err
	}
	return out, nil
}
