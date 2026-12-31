package boltstore

import (
	"encoding/json"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/reallyoldfogie/mc-agent/memorystore"
	"github.com/reallyoldfogie/mc-agent/memorystore/storetest"
	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"
)

func TestConformance(t *testing.T) {
	storetest.Run(t, New)
}

const crashWorkerEnv = "BOLTSTORE_CRASH_WORKER"

func TestMain(m *testing.M) {
	if os.Getenv(crashWorkerEnv) == "1" {
		runCrashWorker()
		return
	}
	os.Exit(m.Run())
}

// runCrashWorker opens a Store and commits one sighting per iteration in
// a tight sequential loop forever — see TestCrashSafety.
func runCrashWorker() {
	dir := os.Getenv("BOLTSTORE_CRASH_DIR")
	store, err := New(memorystore.Config{Dir: dir, AgentName: "crashbot"})
	if err != nil {
		os.Exit(1)
	}
	for i := 0; ; i++ {
		_ = store.RecordSighting(memorystore.Sighting{
			ItemOrBlockName: "minecraft:iron_ore",
			Position:        memorystore.Position{X: i},
			ObservedAt:      time.Now(),
		})
	}
}

// TestCrashSafety is boltstore's counterpart to jsonstore's test of the
// same name — see that one's doc comment for the overall approach. bbolt
// commits are already durable/atomic by construction (fsync-backed
// commit, copy-on-write b-tree), so this is confirming that guarantee
// actually holds the way this package uses the library, not re-testing
// bbolt itself.
func TestCrashSafety(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns subprocesses; skip with -short")
	}

	for trial := range 20 {
		dir := t.TempDir()

		cmd := exec.Command(os.Args[0], "-test.run=^TestCrashSafety$", "-test.v")
		cmd.Env = append(os.Environ(), crashWorkerEnv+"=1", "BOLTSTORE_CRASH_DIR="+dir)
		require.NoError(t, cmd.Start())

		time.Sleep(time.Duration(rand.Intn(4000)) * time.Microsecond)
		_ = cmd.Process.Kill()
		_ = cmd.Wait()

		path := filepath.Join(dir, "crashbot.bbolt")
		if _, err := os.Stat(path); os.IsNotExist(err) {
			continue // killed before the file was ever created
		}

		reopened, err := New(memorystore.Config{Dir: dir, AgentName: "crashbot"})
		require.NoError(t, err, "trial %d: store must reload cleanly after a mid-write kill", trial)

		got, found, err := reopened.NearestSighting("minecraft:iron_ore", memorystore.Position{}, memorystore.SightingQuery{})
		require.NoError(t, err, "trial %d: reading back after a mid-write kill must not error", trial)
		if found {
			require.GreaterOrEqual(t, got.Position.X, 0, "trial %d: recovered record must be one of the committed writes, not garbage", trial)
		}
		_ = reopened.Close()
	}
}

// TestNewRemovesOrphanedSightings: a store written before RecordSighting
// replaced a superseded item can hold sightings the position index no
// longer points at. Nothing but NearestSighting can see those, so New
// removes them and leaves every indexed sighting alone.
func TestNewRemovesOrphanedSightings(t *testing.T) {
	dir := t.TempDir()
	store, err := New(memorystore.Config{Dir: dir, AgentName: "bot"})
	require.NoError(t, err)
	kept := memorystore.Position{X: 1, Y: 110, Z: -5}
	require.NoError(t, store.RecordSighting(memorystore.Sighting{ItemOrBlockName: "minecraft:coal_ore", Position: kept, ObservedAt: time.Now()}))
	require.NoError(t, store.Close())

	// Write the two orphan shapes the old RecordSighting could leave:
	// no index entry at all, and an index entry naming another item.
	noIndex := memorystore.Position{X: 529, Y: 105, Z: -45}
	otherIndex := memorystore.Position{X: 1010, Y: 102, Z: -74}
	db, err := bolt.Open(filepath.Join(dir, "bot.bbolt"), 0o644, nil)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bolt.Tx) error {
		for _, pos := range []memorystore.Position{noIndex, otherIndex} {
			s := memorystore.Sighting{ItemOrBlockName: "minecraft:coal_ore", Position: pos, ObservedAt: time.Now()}
			data, err := json.Marshal(s)
			if err != nil {
				return err
			}
			if err := tx.Bucket(sightingsBucket).Put(sightingKey(s), data); err != nil {
				return err
			}
		}
		return tx.Bucket(positionIndexBucket).Put(positionKey(otherIndex), []byte("minecraft:stone"))
	}))
	require.NoError(t, db.Close())

	store, err = New(memorystore.Config{Dir: dir, AgentName: "bot"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	got, found, err := store.NearestSighting("minecraft:coal_ore", noIndex, memorystore.SightingQuery{})
	require.NoError(t, err)
	require.True(t, found, "the indexed sighting must survive")
	require.Equal(t, kept, got.Position, "both orphans must be gone, leaving only the indexed sighting")
}
