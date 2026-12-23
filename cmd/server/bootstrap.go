// Bootstrap-time hooks that run after the DI container is built but
// before the HTTP server starts listening. These are deliberately
// best-effort: any failure here only warns and does NOT abort startup.
// The reasoning is that an operator running with a misconfigured env
// var should still be able to bring the server up (and fix the issue
// from the running instance) rather than have a typo brick the deploy.
package main

import (
	"context"
	"errors"
	"os"
	"strings"

	"go.uber.org/dig"

	apprepo "github.com/Tencent/WeKnora/internal/application/repository"
	"github.com/Tencent/WeKnora/internal/application/service"
	"github.com/Tencent/WeKnora/internal/logger"
	"github.com/Tencent/WeKnora/internal/types"
	"github.com/Tencent/WeKnora/internal/types/interfaces"
)

// bootstrapEnvVar is the env var that names the WeCom userid of the user
// who may be promoted to system administrator when the deployment has no
// existing system administrators.
//
// Why an env var (vs a CLI subcommand)?
//   - Zero-friction in docker-compose / k8s deploys: set it once in the
//     manifest and an existing matching account is auto-promoted on
//     startup (or after WeCom / dev login), with no extra ops step.
//   - Idempotent: if the user is already a system admin, bootstrapping is
//     a no-op.
//   - Safe to leave set: once at least one system admin exists, the env
//     var stops granting privileges. That prevents a UI revoke from being
//     silently undone on the next restart.
const bootstrapEnvVar = service.BootstrapSystemAdminUserIDEnv

// runStartupBootstrap consults the env and applies any one-shot
// bootstrap actions. Currently it only handles system-admin promotion;
// future bootstrap steps (default model seeding, etc.) can be added
// here as additional dig.Invoke calls.
func runStartupBootstrap(c *dig.Container) {
	ctx := context.Background()

	// Legacy hash repair for migration 000065 placeholder rows. Invoked each
	// startup but short-circuits with a cheap EXISTS once every row is
	// backfilled (no api_key decryption on the steady-state path).
	if err := c.Invoke(func(apiKeySvc interfaces.TenantAPIKeyService) {
		if n, err := apiKeySvc.BackfillMissingKeyHashes(ctx); err != nil {
			logger.Warnf(ctx, "[bootstrap] tenant api key hash backfill failed: %v", err)
		} else if n > 0 {
			logger.Infof(ctx, "[bootstrap] backfilled %d legacy tenant api key hash(es)", n)
		}
	}); err != nil {
		logger.Warnf(ctx, "[bootstrap] failed to resolve TenantAPIKeyService: %v", err)
	}

	userid := strings.TrimSpace(os.Getenv(bootstrapEnvVar))
	if userid == "" {
		return
	}
	if strings.EqualFold(userid, "admin") {
		logger.Warnf(ctx, "[bootstrap] %s=%s: admin is not a bootstrap target", bootstrapEnvVar, userid)
		return
	}
	// dig.Invoke resolves UserService from the container; if user
	// service registration is broken we want to know loudly, but still
	// not abort startup — bootstrap is best-effort.
	if err := c.Invoke(func(userSvc interfaces.UserService) {
		bootstrapSystemAdmin(ctx, userSvc, userid)
	}); err != nil {
		logger.Warnf(ctx, "[bootstrap] failed to resolve UserService: %v", err)
	}
}

// lookupBootstrapUser finds an existing account for the bootstrap userid.
// Lookup order is the exact userid, then the legacy wecom_<userid> name.
// A missing account is returned as (nil, nil); this helper never creates
// a user. Login is responsible for renaming a legacy username to userid.
func lookupBootstrapUser(ctx context.Context, userSvc interfaces.UserService, userid string) (*types.User, error) {
	user, err := userSvc.GetUserByUsername(ctx, userid)
	if err == nil && user != nil {
		return user, nil
	}
	if err != nil && !errors.Is(err, apprepo.ErrUserNotFound) {
		return nil, err
	}
	legacy, legacyErr := userSvc.GetUserByUsername(ctx, "wecom_"+userid)
	if legacyErr != nil {
		if errors.Is(legacyErr, apprepo.ErrUserNotFound) {
			return nil, nil
		}
		return nil, legacyErr
	}
	return legacy, nil
}

// bootstrapSystemAdmin promotes the existing user identified by `userid`
// to system administrator only when the deployment currently has no
// system admins. The function is idempotent and non-fatal — it warns
// and returns on every error path.
//
// The bootstrap object is a WeCom userid, not an email. Startup looks up
// userid then wecom_<userid>, promotes without renaming, and never
// creates a user: account creation has side effects (password hashing,
// tenant assignment, audit) that we don't want to short-circuit. Login
// is responsible for renaming a legacy wecom_<userid> username to userid.
// This startup hook remains for accounts that already exist before the
// env var was configured.
func bootstrapSystemAdmin(ctx context.Context, userSvc interfaces.UserService, userid string) {
	userid = strings.TrimSpace(userid)
	if userid == "" || strings.EqualFold(userid, "admin") {
		return
	}
	user, err := lookupBootstrapUser(ctx, userSvc, userid)
	if err != nil {
		logger.Warnf(ctx,
			"[bootstrap] %s=%s: user lookup failed (have they signed in yet?): %v",
			bootstrapEnvVar, userid, err)
		return
	}
	if user == nil {
		logger.Warnf(ctx,
			"[bootstrap] %s=%s: no matching user (will retry on next restart)",
			bootstrapEnvVar, userid)
		return
	}
	if user.IsSystemAdmin {
		logger.Infof(ctx,
			"[bootstrap] %s=%s: user %s is already a system admin (no-op)",
			bootstrapEnvVar, userid, user.ID)
		return
	}
	_, total, err := userSvc.ListSystemAdmins(ctx, 0, 1)
	if err != nil {
		logger.Warnf(ctx,
			"[bootstrap] %s=%s: cannot verify existing system admins, skipping promotion: %v",
			bootstrapEnvVar, userid, err)
		return
	}
	if total > 0 {
		logger.Infof(ctx,
			"[bootstrap] %s=%s: %d system admin(s) already exist; not promoting user %s",
			bootstrapEnvVar, userid, total, user.ID)
		return
	}
	user.IsSystemAdmin = true
	if err := userSvc.UpdateUser(ctx, user); err != nil {
		logger.Warnf(ctx,
			"[bootstrap] %s=%s: failed to promote user %s: %v",
			bootstrapEnvVar, userid, user.ID, err)
		return
	}
	logger.Infof(ctx,
		"[bootstrap] promoted user %s (%s) to system admin via %s",
		user.ID, user.Username, bootstrapEnvVar)
}
