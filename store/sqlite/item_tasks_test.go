package sqlite

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	c "github.com/0xfakeSpike/ollupi/conversation"
	"github.com/0xfakeSpike/ollupi/store"
)

// Restore the shape used by migration tests that rewind the schema version.
func downgradeToV43(t *testing.T, s *Store) {
	t.Helper()
	downgradeToV46(t, s)
	ddl, err := migrations.ReadFile("migrations/0004_tasks.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.g.Exec(`
        DROP INDEX items_task_id;
        DROP INDEX items_task_queue;
        ALTER TABLE items DROP COLUMN task_id;
        ALTER TABLE items DROP COLUMN task_queued_at;
        ALTER TABLE items DROP COLUMN task_started_at;
        ALTER TABLE items DROP COLUMN task_caller;
        PRAGMA user_version=43;
    ` + string(ddl)).Error; err != nil {
		t.Fatal(err)
	}
}

func launchItem(t *testing.T, s *Store, thread, task string) {
	t.Helper()
	start(t, s, "u", thread)
	update(t, s, func(tx store.Tx) error {
		return tx.Advance(thread,
			c.Entry{Turn: "t1", Body: c.ModelResponded{Response: "r"}},
			c.Entry{Turn: "t1", Item: "call", Body: c.ToolCall{Call: "a", Response: "r", Tool: "read_file", Arguments: `{"path":"a.txt"}`, Prepared: json.RawMessage(`{"plan":1}`)}},
			c.Entry{Turn: "t1", Item: "call", Body: c.ToolStarted{}},
			c.Entry{Turn: "t1", Item: "call", Body: c.TaskLaunched{Task: task, Caller: json.RawMessage(`{"Root":"/private","Role":"agent"}`)}},
			c.Entry{Turn: "t1", Item: "call", Body: c.ToolResult{}},
		)
	})
}

func TestUpgradeKeepsPendingAndClaimedTasksOnTheirItems(t *testing.T) {
	home := t.TempDir()
	s := open(t, home)
	launchItem(t, s, "one", "queued")
	launchItem(t, s, "two", "claimed")
	downgradeToV43(t, s)
	const call = `{"Root":"/original","Deferred":["later"],"Tool":"read_file","Arguments":{"path":"a.txt"},"Prepared":{"plan":1}}`
	at := time.Now().UTC().Truncate(time.Second)
	if err := s.g.Exec(`INSERT INTO tasks (id,user_id,thread_id,turn_id,item_id,call,created_at,started_at)
        VALUES ('queued','u','one','t1','call',?,?,NULL),('claimed','u','two','t1','call',?,?,?)`,
		call, at, call, at.Add(time.Second), at.Add(2*time.Second)).Error; err != nil {
		t.Fatal(err)
	}
	s.Close()
	s = open(t, home)
	if s.g.Migrator().HasTable("tasks") {
		t.Fatal("obsolete task table still exists")
	}
	queue := read(t, s, func(r store.Reader) ([]store.Runnable, error) { return r.Tasks(2, nil) })
	if len(queue) != 2 || queue[0].ID != "queued" || queue[1].ID != "claimed" {
		t.Fatal(queue)
	}
	for i, job := range queue {
		task := read(t, s, func(r store.Reader) (store.Task, error) { return r.Task(job.ID) })
		if task.Thread != job.Thread || task.Item != "call" || task.User != "u" || task.Turn != "t1" ||
			task.Call.Arguments != `{"path":"a.txt"}` || string(task.Call.Prepared) != `{"plan":1}` ||
			string(task.Caller) != `{"Root":"/original","Deferred":["later"]}` || !task.Created.Equal(at.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("wrong invocation: %+v", task)
		}
		if (i == 0 && task.Started != nil) || (i == 1 && (task.Started == nil || !task.Started.Equal(at.Add(2*time.Second)))) {
			t.Fatal(task.Started)
		}
	}
	if jobs := read(t, s, func(r store.Reader) ([]store.Runnable, error) { return r.Tasks(2, []string{"u"}) }); len(jobs) != 0 {
		t.Fatal(jobs)
	}
}

func TestUnmatchedLegacyTaskRollsBackUpgrade(t *testing.T) {
	s := open(t, t.TempDir())
	start(t, s, "u", "one")
	downgradeToV43(t, s)
	if err := s.g.Exec(`INSERT INTO tasks (id,user_id,thread_id,turn_id,item_id,call,created_at)
        VALUES ('lost','u','one','t1','missing','{}',CURRENT_TIMESTAMP)`).Error; err != nil {
		t.Fatal(err)
	}
	if err := migrateStore(s.g); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("bad upgrade: %v", err)
	}
	var n int
	if err := s.g.Raw("SELECT count(*) FROM tasks WHERE id='lost'").Scan(&n).Error; err != nil || n != 1 || s.g.Migrator().HasColumn("items", "task_id") {
		t.Fatalf("partial upgrade: %v, n=%d", err, n)
	}
}

func TestTaskClaimAndReportAreAtomicWithItemState(t *testing.T) {
	s := open(t, t.TempDir())
	var leaked bool
	sub := s.Feed().SubscribeAll(func(e store.Event) {
		if e.Change != nil {
			for _, entry := range e.Change.Entries {
				if b, ok := entry.Body.(c.TaskLaunched); ok && b.Caller != nil {
					leaked = true
				}
			}
		}
	})
	defer sub.Close()
	launchItem(t, s, "one", "task")
	var entry string
	if err := s.g.Raw("SELECT body FROM items WHERE thread_id='one' AND id='call'").Scan(&entry).Error; err != nil || entry == "" || leaked || strings.Contains(entry, "private") {
		t.Fatalf("caller in public data: %v %t %s", err, leaked, entry)
	}
	claim := func(tx store.Tx) error { return tx.StartTask("task", time.Now().UTC()) }
	update(t, s, claim)
	if err := s.Update(t.Context(), claim); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("second claim: %v", err)
	}
	report := func(tx store.Tx) error {
		return tx.Advance("one", c.Entry{Turn: "t1", Item: "report", Body: c.TaskReported{Task: "task", Launch: "call", Output: json.RawMessage(`"done"`)}})
	}
	abort := errors.New("rollback")
	if err := s.Update(t.Context(), func(tx store.Tx) error {
		if err := report(tx); err != nil {
			return err
		}
		if _, err := tx.Task("task"); !errors.Is(err, store.ErrNotFound) {
			return errors.New("reported item still queued")
		}
		return abort
	}); !errors.Is(err, abort) {
		t.Fatal(err)
	}
	task := read(t, s, func(r store.Reader) (store.Task, error) { return r.Task("task") })
	if task.Started == nil || !strings.Contains(string(task.Caller), "/private") {
		t.Fatal(task)
	}
	update(t, s, report)
	var left int
	if err := s.g.Raw(`SELECT count(*) FROM items WHERE task_id IS NOT NULL OR task_started_at IS NOT NULL
        OR task_caller IS NOT NULL OR task_queued_at IS NOT NULL`).Scan(&left).Error; err != nil || left != 0 {
		t.Fatalf("execution metadata retained: %v %d", err, left)
	}
	if it := view(t, s, "one").Items[1]; !it.Reported || it.Task != "task" {
		t.Fatal(it)
	}
}
