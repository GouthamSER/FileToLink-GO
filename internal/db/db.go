// Package db wraps MongoDB (users + bans). Runs in "disabled" mode when
// DATABASE_URI is empty, exactly like the Python bot.
package db

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"
)

// User is a stored bot user.
type User struct {
	ID         int64  `bson:"id"`
	Name       string `bson:"name"`
	AccessHash int64  `bson:"access_hash,omitempty"`
}

// Ban is a banned user record.
type Ban struct {
	ID       int64     `bson:"id"`
	Name     string    `bson:"name"`
	Username string    `bson:"username"`
	Reason   string    `bson:"reason"`
	BannedBy int64     `bson:"banned_by"`
	BannedAt time.Time `bson:"banned_at"`
}

// DB is the database handle.
type DB struct {
	client *mongo.Client
	users  *mongo.Collection
	bans   *mongo.Collection

	mu        sync.RWMutex
	banCache  map[int64]struct{}
	banLoaded bool

	seen sync.Map // users touched in this process (skip repeated writes)
}

// Connect opens the database. Empty uri => disabled mode.
func Connect(ctx context.Context, uri, name string) (*DB, error) {
	d := &DB{banCache: map[int64]struct{}{}}
	if uri == "" {
		slog.Warn("DATABASE_URI not set. Running with database disabled.")
		d.banLoaded = true
		return d, nil
	}
	c, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		return nil, err
	}
	d.client = c
	d.users = c.Database(name).Collection("users")
	d.bans = c.Database(name).Collection("banned_users")
	return d, nil
}

// Close disconnects.
func (d *DB) Close(ctx context.Context) {
	if d.client != nil {
		_ = d.client.Disconnect(ctx)
	}
}

// Enabled reports whether a real database is attached.
func (d *DB) Enabled() bool { return d.users != nil }

// EnsureUser upserts the user (refreshing access_hash). Returns true if brand new.
func (d *DB) EnsureUser(ctx context.Context, id int64, name string, hash int64) (bool, error) {
	if d.users == nil {
		return false, nil
	}
	if _, ok := d.seen.Load(id); ok {
		return false, nil
	}
	set := bson.M{}
	if hash != 0 {
		set["access_hash"] = hash
	}
	upd := bson.M{"$setOnInsert": bson.M{"id": id, "name": name}}
	if len(set) > 0 {
		upd["$set"] = set
	}
	res, err := d.users.UpdateOne(ctx, bson.M{"id": id}, upd, options.Update().SetUpsert(true))
	if err != nil {
		return false, err
	}
	d.seen.Store(id, struct{}{})
	return res.UpsertedCount > 0, nil
}

// AccessHash returns the stored access hash (0 if unknown).
func (d *DB) AccessHash(ctx context.Context, id int64) int64 {
	if d.users == nil {
		return 0
	}
	var u User
	if err := d.users.FindOne(ctx, bson.M{"id": id}).Decode(&u); err != nil {
		return 0
	}
	return u.AccessHash
}

// TotalUsers counts users.
func (d *DB) TotalUsers(ctx context.Context) int64 {
	if d.users == nil {
		return 0
	}
	n, _ := d.users.CountDocuments(ctx, bson.M{})
	return n
}

// EachUser streams every stored user to fn (stop when fn returns false).
func (d *DB) EachUser(ctx context.Context, fn func(User) bool) error {
	if d.users == nil {
		return nil
	}
	cur, err := d.users.Find(ctx, bson.M{})
	if err != nil {
		return err
	}
	defer cur.Close(ctx)
	for cur.Next(ctx) {
		var u User
		if err := cur.Decode(&u); err != nil {
			continue
		}
		if !fn(u) {
			break
		}
	}
	return cur.Err()
}

// DeleteUser removes a user.
func (d *DB) DeleteUser(ctx context.Context, id int64) {
	if d.users == nil {
		return
	}
	_, _ = d.users.DeleteMany(ctx, bson.M{"id": id})
	d.seen.Delete(id)
}

// ───────────── ban system ─────────────

func (d *DB) loadBans(ctx context.Context) {
	d.mu.RLock()
	loaded := d.banLoaded
	d.mu.RUnlock()
	if loaded {
		return
	}
	cur, err := d.bans.Find(ctx, bson.M{}, options.Find().SetProjection(bson.M{"id": 1}))
	if err != nil {
		slog.Error("failed loading ban list", "err", err)
		return // retry next call
	}
	defer cur.Close(ctx)
	d.mu.Lock()
	defer d.mu.Unlock()
	for cur.Next(ctx) {
		var b Ban
		if cur.Decode(&b) == nil {
			d.banCache[b.ID] = struct{}{}
		}
	}
	d.banLoaded = true
}

// IsBanned checks the (cached) ban list.
func (d *DB) IsBanned(ctx context.Context, id int64) bool {
	if d.bans != nil {
		d.loadBans(ctx)
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	_, ok := d.banCache[id]
	return ok
}

// BanUser stores a ban.
func (d *DB) BanUser(ctx context.Context, b Ban) error {
	if d.bans != nil {
		d.loadBans(ctx)
	}
	d.mu.Lock()
	d.banCache[b.ID] = struct{}{}
	d.mu.Unlock()
	if d.bans == nil {
		return nil
	}
	b.BannedAt = time.Now().UTC()
	_, err := d.bans.UpdateOne(ctx, bson.M{"id": b.ID}, bson.M{"$set": b}, options.Update().SetUpsert(true))
	return err
}

// UnbanUser removes a ban; returns whether the user was banned.
func (d *DB) UnbanUser(ctx context.Context, id int64) bool {
	if d.bans != nil {
		d.loadBans(ctx)
	}
	d.mu.Lock()
	_, was := d.banCache[id]
	delete(d.banCache, id)
	d.mu.Unlock()
	if d.bans != nil {
		if res, err := d.bans.DeleteOne(ctx, bson.M{"id": id}); err == nil && res.DeletedCount > 0 {
			was = true
		}
	}
	return was
}

// GetBan returns the ban record (nil if none / no DB).
func (d *DB) GetBan(ctx context.Context, id int64) *Ban {
	if d.bans == nil {
		return nil
	}
	var b Ban
	if d.bans.FindOne(ctx, bson.M{"id": id}).Decode(&b) != nil {
		return nil
	}
	return &b
}

// Banned lists the most recent bans.
func (d *DB) Banned(ctx context.Context, limit int64) []Ban {
	if d.bans == nil {
		return nil
	}
	cur, err := d.bans.Find(ctx, bson.M{}, options.Find().SetSort(bson.M{"banned_at": -1}).SetLimit(limit))
	if err != nil {
		return nil
	}
	defer cur.Close(ctx)
	var out []Ban
	_ = cur.All(ctx, &out)
	return out
}

// TotalBanned counts bans.
func (d *DB) TotalBanned(ctx context.Context) int {
	if d.bans != nil {
		d.loadBans(ctx)
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	return len(d.banCache)
}
