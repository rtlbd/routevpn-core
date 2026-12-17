package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/rtlbd/routevpn-core/internal/admin"
	"github.com/rtlbd/routevpn-core/internal/app/api"
	"github.com/rtlbd/routevpn-core/internal/app/worker"
	"github.com/rtlbd/routevpn-core/internal/audit"
	"github.com/rtlbd/routevpn-core/internal/auth"
	"github.com/rtlbd/routevpn-core/internal/cards"
	"github.com/rtlbd/routevpn-core/internal/devices"
	"github.com/rtlbd/routevpn-core/internal/engines"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
	"github.com/rtlbd/routevpn-core/internal/platform/database/dbtest"
	"github.com/rtlbd/routevpn-core/internal/platform/logger"
	"github.com/rtlbd/routevpn-core/internal/subscriptions"
)

func testKey(b byte) []byte { return bytes.Repeat([]byte{b}, 32) }

func writeKeyFile(t *testing.T, content string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAPIServiceNameMatches(t *testing.T) {
	if apiServiceName != api.ServiceName {
		t.Fatalf("apiServiceName %q, API uses %q", apiServiceName, api.ServiceName)
	}
	if workerServiceName != worker.ServiceName {
		t.Fatalf("workerServiceName %q, worker uses %q", workerServiceName, worker.ServiceName)
	}
}

func TestParseRotateArgs(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want rotateOptions
	}{
		{[]string{"--new-key-file", "/k"}, rotateOptions{newKeyFile: "/k"}},
		{[]string{"--new-key-file=/k", "--dry-run"}, rotateOptions{newKeyFile: "/k", dryRun: true}},
		{[]string{"--dry-run", "--abandon-unsealed-cards", "--new-key-file", "/k"}, rotateOptions{newKeyFile: "/k", dryRun: true, abandonUnsealedCards: true}},
	} {
		got, err := parseRotateArgs(tc.args)
		if err != nil || got != tc.want {
			t.Errorf("%v: %+v %v", tc.args, got, err)
		}
	}
}

func TestReadKeyFile(t *testing.T) {
	key := testKey(9)
	enc := base64.StdEncoding.EncodeToString(key)
	for _, content := range []string{enc, enc + "\n", "  " + enc + "\r\n"} {
		got, err := readKeyFile(writeKeyFile(t, content))
		if err != nil || !bytes.Equal(got, key) {
			t.Errorf("%q: %v", content, err)
		}
	}
	short := base64.StdEncoding.EncodeToString(testKey(9)[:16])
	for name, content := range map[string]string{
		"empty":      "",
		"short key":  short,
		"not base64": "not-base64-" + strings.Repeat("x", 40),
		"raw bytes":  string(key),
		"too large":  strings.Repeat(enc, 40),
	} {
		_, err := readKeyFile(writeKeyFile(t, content))
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if content != "" && strings.Contains(err.Error(), content[:8]) {
			t.Errorf("%s: file content in the error: %v", name, err)
		}
	}
	if _, err := readKeyFile(t.TempDir()); err == nil {
		t.Error("a directory was accepted")
	}
	if _, err := readKeyFile(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Error("a missing file was accepted")
	}
}

func TestLoadCurrentTOTPKey(t *testing.T) {
	key := testKey(5)
	enc := base64.StdEncoding.EncodeToString(key)
	for name, src := range map[string]config.Source{
		"value": config.FromMap(map[string]string{totpKeyEnv: enc}, nil),
		"file":  config.FromMap(map[string]string{totpKeyEnv + "_FILE": "/run/secrets/k"}, map[string]string{"/run/secrets/k": enc + "\n"}),
	} {
		got, err := loadCurrentTOTPKey(src)
		if err != nil || !bytes.Equal(got, key) {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := base64.StdEncoding.EncodeToString(key[:31])
	for name, src := range map[string]config.Source{
		"missing":      config.FromMap(nil, nil),
		"both":         config.FromMap(map[string]string{totpKeyEnv: enc, totpKeyEnv + "_FILE": "/k"}, map[string]string{"/k": enc}),
		"unreadable":   config.FromMap(map[string]string{totpKeyEnv + "_FILE": "/nope"}, nil),
		"wrong length": config.FromMap(map[string]string{totpKeyEnv: bad}, nil),
	} {
		_, err := loadCurrentTOTPKey(src)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), enc[:8]) || strings.Contains(err.Error(), bad[:8]) {
			t.Errorf("%s: key in the error: %v", name, err)
		}
	}
}

// nopLimiter, noDevices and noSessions satisfy the card service's
// dependencies; creating and listing cards does not call them.
type (
	nopLimiter struct{ cards.Limiter }
	noDevices  struct{ cards.DeviceBinder }
	noSessions struct{ cards.Sessions }
	noManager  struct{ subscriptions.Manager }
)

func cardService(t *testing.T, pool *pgxpool.Pool, secret []byte) *cards.Service {
	t.Helper()
	key, err := cards.DeriveKey(secret)
	if err != nil {
		t.Fatal(err)
	}
	s, err := cards.NewService(cards.Config{Pool: pool, Subs: subscriptions.NewService(pool, noManager{}, logger.Discard(), nil),
		Limiter: nopLimiter{}, Log: logger.Discard(), Key: key, Devices: noDevices{}, Sessions: noSessions{},
		Roles: admin.Repository{}, CustomerRole: admin.RoleCustomer})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRotateTOTPKeyCommand(t *testing.T) {
	pool, appURL := dbtest.NewMigratedPool(t)
	ctx := context.Background()
	oldKey, newKey, wrongKey := testKey(1), testKey(2), testKey(3)
	newKeyB64 := base64.StdEncoding.EncodeToString(newKey)
	newFile := writeKeyFile(t, newKeyB64+"\n")
	oldBox, _ := auth.NewSecretBox(oldKey)
	newBox, _ := auth.NewSecretBox(newKey)
	cmd := func(current []byte, args ...string) (string, error) {
		var out bytes.Buffer
		err := execute(ctx, deps{pool: pool, totpKey: func() ([]byte, error) { return bytes.Clone(current), nil }},
			append([]string{"rotate-totp-key"}, args...), nil, &out)
		return out.String(), err
	}
	audited := func() int {
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action = 'auth.totp_key_rotated'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Three authenticators and a batch of cards under the old key.
	secrets := map[uuid.UUID][]byte{}
	for range 3 {
		var id uuid.UUID
		if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES (gen_random_uuid()::text || '@example.com', '!') RETURNING id`).
			Scan(&id); err != nil {
			t.Fatal(err)
		}
		secret, _ := auth.NewTOTPSecret()
		sealed, _ := oldBox.Seal(id, secret)
		if _, err := pool.Exec(ctx, `INSERT INTO user_totp (user_id, secret_ciphertext, enabled_at) VALUES ($1, $2, now())`, id, sealed); err != nil {
			t.Fatal(err)
		}
		secrets[id] = secret
	}
	var planID, maker uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO plans (code, name, duration_days, device_limit) VALUES ('cards', 'Cards', 30, 1) RETURNING id`).
		Scan(&planID); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES ('maker@example.com', '!') RETURNING id`).Scan(&maker); err != nil {
		t.Fatal(err)
	}
	oldCards := cardService(t, pool, oldKey)
	var numbers []string
	if err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		var err error
		_, numbers, err = oldCards.CreateBatchTx(ctx, tx, cards.NewBatch{Name: "Rotation", PlanID: planID, Count: 5}, maker)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	// Two Core-held device private keys (ADR-0034) under the old key.
	oldSealer, _ := devices.NewKeySealer(oldKey)
	newSealer, _ := devices.NewKeySealer(newKey)
	var owner, deviceA, deviceB uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO users (email, password_hash) VALUES ('devices@example.com', '!') RETURNING id`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	deviceKeys := map[uuid.UUID][]byte{}
	for _, dev := range []*uuid.UUID{&deviceA, &deviceB} {
		if err := pool.QueryRow(ctx, `INSERT INTO devices (user_id, name, platform) VALUES ($1, 'Phone', 'android') RETURNING id`, owner).
			Scan(dev); err != nil {
			t.Fatal(err)
		}
		private := bytes.Repeat([]byte{byte(len(deviceKeys) + 40)}, 32)
		public := bytes.Repeat([]byte{byte(len(deviceKeys) + 60)}, 32)
		keyID := uuid.New()
		sealed, err := oldSealer.Seal(keyID, private)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `INSERT INTO device_keys (id, device_id, public_key, private_key_sealed) VALUES ($1, $2, $3, $4)`,
			keyID, *dev, public, sealed); err != nil {
			t.Fatal(err)
		}
		deviceKeys[keyID] = private
	}
	deviceKeysOpen := func(s *devices.KeySealer) bool {
		t.Helper()
		for id, private := range deviceKeys {
			var sealed []byte
			if err := pool.QueryRow(ctx, `SELECT private_key_sealed FROM device_keys WHERE id = $1`, id).Scan(&sealed); err != nil {
				t.Fatal(err)
			}
			got, err := s.Open(id, sealed)
			if err != nil || !bytes.Equal(got, private) {
				return false
			}
		}
		return true
	}
	// One Core-held server private key (ADR-0035) under the old key.
	oldEngineSealer, _ := engines.SealerFor(oldKey)
	newEngineSealer, _ := engines.SealerFor(newKey)
	var engineNode uuid.UUID
	if err := pool.QueryRow(ctx, `INSERT INTO vpn_nodes (name, country_code, city, region_code, public_host, vpn_port, max_peers, bandwidth_mbps)
		VALUES ('rot-1', 'SG', 'Singapore', 'sg', 'rot-1.example.net', 51820, 10, 100) RETURNING id`).Scan(&engineNode); err != nil {
		t.Fatal(err)
	}
	engineRow, enginePrivate := uuid.New(), bytes.Repeat([]byte{77}, 32)
	engineSealed, err := oldEngineSealer.Seal(engineRow, enginePrivate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vpn_managed_engines (id, node_id, engine_id, private_key_sealed, public_key, key_source)
		VALUES ($1, $2, 'awg0', $3, $4, 'generated')`, engineRow, engineNode, engineSealed, bytes.Repeat([]byte{78}, 32)); err != nil {
		t.Fatal(err)
	}
	engineKeyOpens := func(s *devices.KeySealer) bool {
		t.Helper()
		var sealed []byte
		if err := pool.QueryRow(ctx, `SELECT private_key_sealed FROM vpn_managed_engines WHERE id = $1`, engineRow).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		got, err := s.Open(engineRow, sealed)
		return err == nil && bytes.Equal(got, enginePrivate)
	}
	// One connection-probe peer key (ADR-0039) under the old key.
	oldProbeSealer, _ := devices.NewProbeKeySealer(oldKey)
	newProbeSealer, _ := devices.NewProbeKeySealer(newKey)
	probeRow, probePrivate := uuid.New(), bytes.Repeat([]byte{79}, 32)
	probeSealed, err := oldProbeSealer.Seal(probeRow, probePrivate)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO vpn_probe_peers (id, node_id, engine_id, public_key, private_key_sealed, address)
		VALUES ($1, $2, 'default', $3, $4, '10.200.255.254/32')`, probeRow, engineNode, bytes.Repeat([]byte{80}, 32), probeSealed); err != nil {
		t.Fatal(err)
	}
	probeKeyOpens := func(s *devices.KeySealer) bool {
		t.Helper()
		var sealed []byte
		if err := pool.QueryRow(ctx, `SELECT private_key_sealed FROM vpn_probe_peers WHERE id = $1`, probeRow).Scan(&sealed); err != nil {
			t.Fatal(err)
		}
		got, err := s.Open(probeRow, sealed)
		return err == nil && bytes.Equal(got, probePrivate)
	}
	totpOpens := func(box *auth.SecretBox) bool {
		t.Helper()
		for id, secret := range secrets {
			var sealed []byte
			if err := pool.QueryRow(ctx, `SELECT secret_ciphertext FROM user_totp WHERE user_id = $1`, id).Scan(&sealed); err != nil {
				t.Fatal(err)
			}
			got, err := box.Open(id, sealed)
			if err != nil || !bytes.Equal(got, secret) {
				return false
			}
		}
		return true
	}
	cardsFound := func(s *cards.Service) int {
		t.Helper()
		found := 0
		for _, n := range numbers {
			list, err := s.ListCards(ctx, pool, cards.CardFilter{Query: n})
			if err != nil {
				t.Fatal(err)
			}
			found += len(list)
		}
		return found
	}
	noLeak := func(out string, err error) {
		t.Helper()
		text := out
		if err != nil {
			text += err.Error()
		}
		leaks := []string{newKeyB64, base64.StdEncoding.EncodeToString(oldKey), base64.StdEncoding.EncodeToString(wrongKey)}
		for _, s := range secrets {
			leaks = append(leaks, auth.EncodeTOTPSecret(s))
		}
		leaks = append(leaks, numbers...)
		for _, k := range deviceKeys {
			leaks = append(leaks, devices.EncodePrivateKey(k))
		}
		for _, l := range leaks {
			if strings.Contains(text, l) {
				t.Fatalf("secret material in the output: %q", text)
			}
		}
	}

	// Dry run: counts, nothing written.
	out, err := cmd(oldKey, "--new-key-file", newFile, "--dry-run")
	noLeak(out, err)
	if err != nil || !strings.Contains(out, "dry run") || !strings.Contains(out, "3 rows: 3 under the configured key") ||
		!strings.Contains(out, "5 cards: 5 under the configured key") || !strings.Contains(out, "2 rows: 2 under the configured key") ||
		!strings.Contains(out, "vpn_managed_engines.private_key_sealed 1 rows: 1 under the configured key") ||
		!strings.Contains(out, "vpn_probe_peers.private_key_sealed 1 rows: 1 under the configured key") {
		t.Fatalf("dry run: %q %v", out, err)
	}
	if !totpOpens(oldBox) || cardsFound(oldCards) != 5 || !deviceKeysOpen(oldSealer) || audited() != 0 {
		t.Fatal("the dry run wrote something")
	}

	// The configured key is not the one the data is under: refused.
	out, err = cmd(wrongKey, "--new-key-file", newFile)
	noLeak(out, err)
	if err == nil || !strings.Contains(err.Error(), "3 user_totp rows, 5 cards, 2 device keys, 1 engine keys, 1 probe peer keys and 0 backup secrets open under neither") {
		t.Fatalf("wrong configured key: %q %v", out, err)
	}
	if !totpOpens(oldBox) || audited() != 0 {
		t.Fatal("a refused rotation wrote something")
	}

	// A running API (a session with its application_name): refused.
	pc, err := pgxpool.ParseConfig(appURL)
	if err != nil {
		t.Fatal(err)
	}
	pc.ConnConfig.RuntimeParams["application_name"] = api.ServiceName
	apiPool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		t.Fatal(err)
	}
	if err := apiPool.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd(oldKey, "--new-key-file", newFile); err == nil || !strings.Contains(err.Error(), "stop every API and worker instance") {
		t.Fatalf("with the API running: %v", err)
	}
	apiPool.Close()
	// A running worker seals engine keys (ADR-0035): refused too.
	pc.ConnConfig.RuntimeParams["application_name"] = worker.ServiceName
	workerPool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		t.Fatal(err)
	}
	if err := workerPool.Ping(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd(oldKey, "--new-key-file", newFile); err == nil || !strings.Contains(err.Error(), "routevpn-worker") {
		t.Fatalf("with the worker running: %v", err)
	}
	workerPool.Close()
	if !totpOpens(oldBox) || audited() != 0 {
		t.Fatal("a refused rotation wrote something")
	}

	// The rotation.
	out, err = cmd(oldKey, "--new-key-file", newFile)
	noLeak(out, err)
	if err != nil || !strings.Contains(out, "rotated") || !strings.Contains(out, "next steps") {
		t.Fatalf("rotate: %q %v", out, err)
	}
	if !totpOpens(newBox) || totpOpens(oldBox) {
		t.Fatal("TOTP secrets are not under the new key only")
	}
	if !deviceKeysOpen(newSealer) || deviceKeysOpen(oldSealer) {
		t.Fatal("device private keys are not under the new key only")
	}
	if !engineKeyOpens(newEngineSealer) || engineKeyOpens(oldEngineSealer) {
		t.Fatal("the engine private key is not under the new key only")
	}
	if !probeKeyOpens(newProbeSealer) || probeKeyOpens(oldProbeSealer) {
		t.Fatal("the probe peer key is not under the new key only")
	}
	newCards := cardService(t, pool, newKey)
	if cardsFound(newCards) != 5 || cardsFound(oldCards) != 0 {
		t.Fatal("card numbers are not looked up under the new key only")
	}
	var meta map[string]any
	if err := pool.QueryRow(ctx, `SELECT metadata FROM audit_logs WHERE action = 'auth.totp_key_rotated'`).Scan(&meta); err != nil {
		t.Fatal(err)
	}
	if meta["authenticators_resealed"] != float64(3) || meta["cards_rekeyed"] != float64(5) || meta["device_keys_resealed"] != float64(2) ||
		meta["engine_keys_resealed"] != float64(1) || meta["probe_keys_resealed"] != float64(1) || meta["via"] != "cli" {
		t.Fatalf("audit metadata %v", meta)
	}
	if res, err := audit.Verify(ctx, pool); err != nil || !res.OK() {
		t.Fatalf("audit chain: %+v %v", res, err)
	}

	// Again, before the configuration was switched: nothing to do.
	out, err = cmd(oldKey, "--new-key-file", newFile)
	if err != nil || !strings.Contains(out, "already rotated") || audited() != 1 {
		t.Fatalf("second run: %q %v", out, err)
	}
	// Again, after the configuration was switched: verification only.
	out, err = cmd(newKey, "--new-key-file", newFile)
	if err != nil || !strings.Contains(out, "nothing to rotate") || !strings.Contains(out, "all stored values open") || audited() != 1 {
		t.Fatalf("run after the switch: %q %v", out, err)
	}
	if !totpOpens(newBox) || cardsFound(newCards) != 5 || !deviceKeysOpen(newSealer) || !engineKeyOpens(newEngineSealer) ||
		!probeKeyOpens(newProbeSealer) {
		t.Fatal("repeated runs changed the data")
	}

	// A card without a sealed number in a live batch: refused unless the
	// operator accepts losing it.
	if _, err := pool.Exec(ctx, `UPDATE cards SET code_sealed = NULL WHERE serial = 1`); err != nil {
		t.Fatal(err)
	}
	nextFile := writeKeyFile(t, base64.StdEncoding.EncodeToString(testKey(4)))
	if _, err := cmd(newKey, "--new-key-file", nextFile); err == nil || !strings.Contains(err.Error(), "--abandon-unsealed-cards") {
		t.Fatalf("unsealed card: %v", err)
	}
	if audited() != 1 || cardsFound(newCards) != 5 {
		t.Fatal("a refused rotation wrote something")
	}
	if out, err := cmd(newKey, "--new-key-file", nextFile, "--abandon-unsealed-cards"); err != nil || audited() != 2 {
		t.Fatalf("abandoning unsealed cards: %q %v", out, err)
	}
	if got := cardsFound(cardService(t, pool, testKey(4))); got != 4 {
		t.Fatalf("%d cards found under the newest key, want 4 (the unsealed one is abandoned)", got)
	}
}
