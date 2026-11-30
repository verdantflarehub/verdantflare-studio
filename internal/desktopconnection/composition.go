package desktopconnection

import (
	"reflect"

	"github.com/jackc/pgx/v5/pgxpool"
)

// UsesRuntime checks instance binding without exposing the pool or authority.
// Production public composition supplies the original *BrowserClient.
func (s *Store) UsesRuntime(pool *pgxpool.Pool, browser BrowserAuthority) bool {
	return s != nil && s.pool == pool && browser != nil &&
		reflect.ValueOf(browser).Kind() == reflect.Pointer && !reflect.ValueOf(browser).IsNil() &&
		reflect.ValueOf(s.browser) == reflect.ValueOf(browser)
}

func (c *CredentialConsumer) ConnectionStore() *Store        { return c.store }
func (c *CredentialConsumer) CoreCaller() CoreIdentityCaller { return c.core }
