package mcp

import (
	"context"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

// AuthorizeUploadWrite implements the registry's real Project consumer. The
// principal has already been resolved by CredentialConsumer for this request.
func (g *Gateway) AuthorizeUploadWrite(ctx context.Context, p project.Principal, i desktopconnection.UploadIntent, ref *project.ContentRef) error {
	_, e := g.AuthorizeProjectTransfer(ctx, p, ProjectTransferRequest{
		Action: "write", Target: ProjectTransferTarget{Kind: "project", ProjectID: i.ProjectID, RevisionID: i.RevisionID},
		ContentRef: ref, WriteID: i.WriteID, SHA256: i.SHA256, Size: &i.Size,
	})
	return e
}

var _ desktopconnection.UploadWriteAuthority = (*Gateway)(nil)
