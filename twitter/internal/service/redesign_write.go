package service

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/meoyawn/clis/twitter/internal/domain"
	"github.com/meoyawn/clis/twitter/internal/service/transaction"
)

var redesignedEntry = regexp.MustCompile(`https://abs\.twimg\.com/x-web/x-web/entry-client-[A-Za-z0-9_-]+\.js`)
var staticModuleImport = regexp.MustCompile(`from["'](\./(?:assets/)?[A-Za-z0-9_-]+\.js)["']`)
var signerModuleImport = regexp.MustCompile("import\\(`(\\./[A-Za-z0-9_-]+\\.js)`\\)\\.then\\(\\w+=>\\w+\\.default\\(\\)\\)")
var createTweetMetadata = regexp.MustCompile("params:\\{id:`([A-Za-z0-9_-]+)`,metadata:\\{\\},name:`CreateTweet`,operationKind:`mutation`,text:null,providedVariables:\\{([^}]+)\\}")
var routeLazyComponent = regexp.MustCompile(`lazyComponent:([A-Za-z_$][A-Za-z0-9_$]*)[,}]`)
var relayVariableName = regexp.MustCompile(`(__relay_internal__pv__[A-Za-z0-9_]+):`)
var authorItemsImport = regexp.MustCompile("import\\(`(\\./[A-Za-z0-9_-]+\\.js)`\\),__vite__mapDeps\\(\\[[0-9,]*\\]\\)\\),`AuthorItems`")
var deleteTweetMetadata = regexp.MustCompile("params:\\{id:`([A-Za-z0-9_-]+)`,metadata:\\{\\},name:`deleteTweetMutation`,operationKind:`mutation`,text:null\\}")

func (c *Client) publicModule(ctx context.Context, base, reference string) (string, []byte, error) {
	parent, err := url.Parse(base)
	if err != nil {
		return "", nil, err
	}
	relative, err := url.Parse(reference)
	if err != nil {
		return "", nil, err
	}
	target := parent.ResolveReference(relative)
	if target.Scheme != "https" || target.Host != "abs.twimg.com" || target.User != nil || target.RawQuery != "" || target.Fragment != "" || !strings.HasPrefix(target.Path, "/x-web/x-web/") {
		return "", nil, fmt.Errorf("unsupported X public module %q", target.String())
	}
	if data, ok := c.publicModules[target.String()]; ok {
		return target.String(), data, nil
	}
	data, err := c.request(ctx, http.MethodGet, target.String(), "", nil)
	if err != nil {
		return "", nil, err
	}
	if c.publicModules == nil {
		c.publicModules = map[string][]byte{}
	}
	c.publicModules[target.String()] = data
	if c.bearer == "" {
		if token := publicBearer.FindString(string(data)); token != "" {
			c.bearer, err = url.QueryUnescape(token)
			if err != nil {
				return "", nil, fmt.Errorf("invalid X public client authorization encoding")
			}
		}
	}
	return target.String(), data, nil
}

// redesignedRoutes loads the public entry graph and returns the route module.
// Modules are cached, so signing and mutation discovery share these requests.
func (c *Client) redesignedRoutes(ctx context.Context) (string, []byte, error) {
	entry := redesignedEntry.FindString(c.bootstrapDocument)
	if entry == "" {
		return "", nil, fmt.Errorf("the redesigned X bootstrap has no public entry module")
	}
	entryURL, source, err := c.publicModule(ctx, entry, "")
	if err != nil {
		return "", nil, err
	}
	imports := staticModuleImport.FindAllSubmatch(source, -1)
	if len(imports) == 0 || len(imports) > 20 {
		return "", nil, fmt.Errorf("the redesigned X entry has an unsupported module graph")
	}
	var routesURL string
	var routes []byte
	for _, dependency := range imports {
		moduleURL, module, err := c.publicModule(ctx, entryURL, string(dependency[1]))
		if err != nil {
			return "", nil, err
		}
		if bytes.Contains(module, []byte("path:`/compose/post`")) {
			routesURL, routes = moduleURL, module
		}
	}
	if routesURL == "" || c.bearer == "" {
		return "", nil, fmt.Errorf("the redesigned X modules do not expose the route table and public client authorization")
	}
	return routesURL, routes, nil
}

// prepareRedesignedSigning discovers only what every authenticated API request
// needs: public client authorization and the transaction signer. Reads must
// not depend on mutation metadata such as CreateTweet.
func (c *Client) prepareRedesignedSigning(ctx context.Context) error {
	routesURL, routes, err := c.redesignedRoutes(ctx)
	if err != nil {
		return err
	}
	signerImport := signerModuleImport.FindSubmatch(routes)
	if signerImport == nil {
		return fmt.Errorf("the redesigned X modules do not expose the signing import")
	}
	_, signer, err := c.publicModule(ctx, routesURL, string(signerImport[1]))
	if err != nil {
		return err
	}
	generator, err := transaction.New(c.bootstrapDocument, string(signer))
	if err != nil {
		return fmt.Errorf("prepare redesigned X per-request signing metadata: %w", err)
	}
	c.transaction = generator
	return nil
}

// composerImport finds the module behind the /compose/post route: the route
// names a lazy loader function, defined elsewhere, that imports the composer.
func composerImport(routes []byte) []byte {
	marker := []byte("path:`/compose/post`")
	start := bytes.Index(routes, marker)
	if start < 0 {
		return nil
	}
	options := routes[start+len(marker):]
	if next := bytes.Index(options, []byte("path:`")); next >= 0 {
		options = options[:next]
	}
	loader := routeLazyComponent.FindSubmatch(options)
	if loader == nil {
		return nil
	}
	definition := regexp.MustCompile("function " + regexp.QuoteMeta(string(loader[1])) + "\\(\\)\\{return [^;]*?import\\(`(\\./[A-Za-z0-9_-]+\\.js)`\\)")
	if match := definition.FindSubmatch(routes); match != nil {
		return match[1]
	}
	return nil
}

func (c *Client) prepareRedesignedCreate(ctx context.Context) error {
	routesURL, routes, err := c.redesignedRoutes(ctx)
	if err != nil {
		return err
	}
	reference := composerImport(routes)
	if reference == nil {
		return fmt.Errorf("the redesigned X modules do not expose the composer import")
	}
	composerURL, composer, err := c.publicModule(ctx, routesURL, string(reference))
	if err != nil {
		return err
	}
	metadata := createTweetMetadata.FindSubmatch(composer)
	for _, dependency := range staticModuleImport.FindAllSubmatch(composer, -1) {
		if metadata != nil {
			break
		}
		_, module, err := c.publicModule(ctx, composerURL, string(dependency[1]))
		if err != nil {
			return err
		}
		metadata = createTweetMetadata.FindSubmatch(module)
	}
	if metadata == nil {
		return fmt.Errorf("the redesigned X composer has no CreateTweet mutation metadata")
	}
	c.operations[domain.CreateOperation().String()] = string(metadata[1])
	c.relayVariables = map[string]bool{}
	// Optional response fragments stay disabled; publication is verified with
	// a separate read of the exact post, including its text, image, and parent.
	for _, variable := range relayVariableName.FindAllSubmatch(metadata[2], -1) {
		name := string(variable[1])
		c.relayVariables[name] = strings.Contains(name, "appviewerisloggedin")
	}
	return nil
}

func (c *Client) PrepareDeletionMetadata(ctx context.Context) error {
	if err := c.PrepareSigning(ctx); err != nil {
		return err
	}
	if !c.redesigned {
		if c.operations[domain.LegacyDeleteOperation().String()] == "" {
			return fmt.Errorf("the X web bundle has no DeleteTweet operation")
		}
		return nil
	}
	if c.operations[domain.DeleteOperation().String()] != "" {
		return nil
	}
	for base, source := range c.publicModules {
		dependency := authorItemsImport.FindSubmatch(source)
		if dependency == nil {
			continue
		}
		_, module, err := c.publicModule(ctx, base, string(dependency[1]))
		if err != nil {
			return err
		}
		metadata := deleteTweetMetadata.FindSubmatch(module)
		if metadata == nil {
			return fmt.Errorf("the X author menu has no deleteTweetMutation metadata")
		}
		c.operations[domain.DeleteOperation().String()] = string(metadata[1])
		return nil
	}
	return fmt.Errorf("the X public modules do not expose the author menu import")
}
