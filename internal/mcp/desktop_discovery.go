package mcp

import (
	"context"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// DiscoveringDesktop tolerates the registry's empty startup snapshot. Policy is
// supplied by controlled runtime configuration, never learned from discovery.
// Only compiled schemas are cached; identity and current directory checks stay
// in the original Desktop for every request. No goroutines or listeners start.
type DiscoveringDesktop struct {
	gateway       *Gateway
	consumer      *desktopconnection.CredentialConsumer
	artifact      *DesktopArtifact
	policy        DesktopPolicy
	image         DesktopImagePolicy
	gate          chan struct{}
	compiled      *Desktop // accessed only while holding gate
	video         *DesktopVideoPolicy
	compiledVideo *Desktop
	audio         *DesktopAudioPolicy
	compiledMedia *Desktop
	blender       *DesktopBlenderPolicy
}

func NewDiscoveringDesktop(g *Gateway, c *desktopconnection.CredentialConsumer, artifact *DesktopArtifact, policy DesktopPolicy, image DesktopImagePolicy) (*DiscoveringDesktop, error) {
	if g == nil || g.httpClient == nil || c == nil || c.ConnectionStore() == nil || artifact == nil || artifact.gateway != g || !artifact.UsesConsumer(c) {
		return nil, project.ErrInvalid
	}
	for _, pin := range []DesktopDomainPolicy{policy.Project, policy.World, policy.Artifact, {Version: image.Version, ToolsSHA256: image.ToolsSHA256}} {
		if !versionPattern.MatchString(pin.Version) || !projectTransferSHA(pin.ToolsSHA256) {
			return nil, project.ErrInvalid
		}
	}
	if err := desktopContentReady(g); err != nil {
		return nil, err
	}
	return &DiscoveringDesktop{gateway: g, consumer: c, artifact: artifact, policy: policy, image: image, gate: make(chan struct{}, 1)}, nil
}

func NewDiscoveringDesktopWithVideo(g *Gateway, c *desktopconnection.CredentialConsumer, artifact *DesktopArtifact, policy DesktopPolicy, image DesktopImagePolicy, video DesktopVideoPolicy) (*DiscoveringDesktop, error) {
	if !versionPattern.MatchString(video.Version) || !projectTransferSHA(video.ToolsSHA256) {
		return nil, project.ErrInvalid
	}
	d, err := NewDiscoveringDesktop(g, c, artifact, policy, image)
	if err != nil {
		return nil, err
	}
	d.video = &video
	return d, nil
}

func NewDiscoveringDesktopWithAudio(g *Gateway, c *desktopconnection.CredentialConsumer, artifact *DesktopArtifact, policy DesktopPolicy, image DesktopImagePolicy, video DesktopVideoPolicy, audio DesktopAudioPolicy) (*DiscoveringDesktop, error) {
	for _, pin := range []DesktopDomainPolicy{audio.Music, audio.Speech} {
		if !versionPattern.MatchString(pin.Version) || !projectTransferSHA(pin.ToolsSHA256) {
			return nil, project.ErrInvalid
		}
	}
	d, err := NewDiscoveringDesktopWithVideo(g, c, artifact, policy, image, video)
	if err != nil {
		return nil, err
	}
	d.audio = &audio
	return d, nil
}

func NewDiscoveringDesktopWithBlender(g *Gateway, c *desktopconnection.CredentialConsumer, artifact *DesktopArtifact, policy DesktopPolicy, image DesktopImagePolicy, video DesktopVideoPolicy, audio DesktopAudioPolicy, blender DesktopBlenderPolicy) (*DiscoveringDesktop, error) {
	if ValidateDesktopBlenderPolicy(blender) != nil {
		return nil, project.ErrInvalid
	}
	d, err := NewDiscoveringDesktopWithAudio(g, c, artifact, policy, image, video, audio)
	if err != nil {
		return nil, err
	}
	d.blender = &blender
	return d, nil
}

func (d *DiscoveringDesktop) StationID() string    { return d.consumer.StationID() }
func (d *DiscoveringDesktop) PublicOrigin() string { return d.consumer.PublicOrigin() }
func (d *DiscoveringDesktop) CredentialConsumer() *desktopconnection.CredentialConsumer {
	return d.consumer
}
func (d *DiscoveringDesktop) Resolve(ctx context.Context, token, connectionID, requestID string) (*desktopconnection.CredentialAuthorization, error) {
	return d.consumer.Resolve(ctx, token, connectionID, requestID)
}

func (d *DiscoveringDesktop) ready(ctx context.Context) (*Desktop, error) {
	return d.readyScope(ctx, desktopconnection.WorkBuddyImageScope)
}

func (d *DiscoveringDesktop) readyScope(ctx context.Context, scope string) (*Desktop, error) {
	if ctx == nil || ctx.Err() != nil {
		return nil, project.ErrDependency
	}
	if !desktopconnection.SupportedWorkBuddyScope(scope) || (scope == desktopconnection.WorkBuddyVideoScope && d.video == nil) || (scope == desktopconnection.WorkBuddyMediaScope && (d.video == nil || d.audio == nil)) {
		return nil, project.ErrForbidden
	}
	select {
	case <-ctx.Done():
		return nil, project.ErrDependency
	case d.gate <- struct{}{}:
	}
	defer func() { <-d.gate }()
	if ctx.Err() != nil {
		return nil, project.ErrDependency
	}
	cached := d.compiled
	if scope == desktopconnection.WorkBuddyVideoScope {
		cached = d.compiledVideo
	}
	if scope == desktopconnection.WorkBuddyMediaScope {
		cached = d.compiledMedia
	}
	if cached != nil {
		// Success does not make the discovered directory permanently trusted.
		if err := cached.current(); err != nil {
			return nil, err
		}
		return cached, nil
	}
	image, err := NewDesktopImage(d.gateway, d.consumer, d.image)
	if err != nil {
		return nil, err
	}
	var compiled *Desktop
	if scope == desktopconnection.WorkBuddyVideoScope || scope == desktopconnection.WorkBuddyMediaScope {
		video, err := NewDesktopVideo(d.gateway, d.consumer, *d.video)
		if err != nil {
			return nil, err
		}
		compiled, err = NewDesktopWithVideo(d.gateway, d.consumer, d.artifact, image, d.policy, video)
		if err != nil {
			return nil, err
		}
	} else {
		compiled, err = NewDesktop(d.gateway, d.consumer, d.artifact, image, d.policy)
		if err != nil {
			return nil, err
		}
	}
	if scope == desktopconnection.WorkBuddyMediaScope {
		audio, err := NewDesktopAudio(d.gateway, d.consumer, *d.audio)
		if err != nil {
			return nil, err
		}
		compiled.audio = audio
		if d.blender != nil {
			blender, err := NewDesktopBlender(d.gateway, d.consumer, *d.blender)
			if err != nil {
				return nil, err
			}
			compiled.blender = blender
		}
	}
	if ctx.Err() != nil {
		return nil, project.ErrDependency
	}
	if scope == desktopconnection.WorkBuddyMediaScope {
		d.compiledMedia = compiled
	} else if scope == desktopconnection.WorkBuddyVideoScope {
		d.compiledVideo = compiled
	} else {
		d.compiled = compiled
	}
	return compiled, nil
}

// bind authorizes before compiling and keeps every later resolver invocation
// bound to that same opaque request. It holds no cache lock across I/O.
func (d *DiscoveringDesktop) bind(ctx context.Context, resolve DesktopArtifactIdentity, first *desktopconnection.CredentialAuthorization) (DesktopArtifactIdentity, *desktopconnection.CredentialAuthorization, error) {
	a, err := desktopRequestIdentity(d.consumer, ctx, resolve, first)
	if err != nil {
		return nil, nil, err
	}
	bound := func(next context.Context) (*desktopconnection.CredentialAuthorization, error) {
		if next == nil || next.Err() != nil {
			return nil, project.ErrForbidden
		}
		current, err := resolve(next)
		if err != nil {
			return nil, err
		}
		if current == nil || !a.SameRequestBinding(current) {
			return nil, project.ErrForbidden
		}
		// The original Desktop rechecks this resolver result before use.
		return current, nil
	}
	return bound, a, nil
}

func (d *DiscoveringDesktop) Check(ctx context.Context, resolve DesktopArtifactIdentity, first *desktopconnection.CredentialAuthorization) (*desktopconnection.CredentialAuthorization, error) {
	bound, a, err := d.bind(ctx, resolve, first)
	if err != nil {
		return nil, err
	}
	compiled, err := d.readyScope(ctx, a.ScopeID())
	if err != nil {
		return nil, err
	}
	return compiled.Check(ctx, bound, a)
}

func (d *DiscoveringDesktop) Tools(ctx context.Context, resolve DesktopArtifactIdentity) ([]ToolDefinition, error) {
	bound, a, err := d.bind(ctx, resolve, nil)
	if err != nil {
		return nil, err
	}
	compiled, err := d.readyScope(ctx, a.ScopeID())
	if err != nil {
		return nil, err
	}
	return compiled.Tools(ctx, bound)
}

func (d *DiscoveringDesktop) Call(ctx context.Context, resolve DesktopArtifactIdentity, name string, raw []byte) (any, int, error) {
	bound, a, err := d.bind(ctx, resolve, nil)
	if err != nil {
		return nil, 403, err
	}
	compiled, err := d.readyScope(ctx, a.ScopeID())
	if err != nil {
		return nil, 503, err
	}
	return compiled.Call(ctx, bound, name, raw)
}
