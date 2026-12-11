package topics

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yatping/herdr-push/internal/herdr"
	"github.com/yatping/herdr-push/internal/notify"
)

// Bot is what a keeper needs of Telegram. *notify.Telegram is one.
type Bot interface {
	CreateTopic(ctx context.Context, name string) (int64, error)
	RenameTopic(ctx context.Context, thread int64, name string) error
	DeleteTopic(ctx context.Context, thread int64) error
}

// Starter is what a keeper needs of Telegram to keep the start message.
// *notify.Telegram is one.
type Starter interface {
	// Starts reports whether a start button may act on the terminal at an
	// address.
	Starts(address string) bool
	// PostStart posts the message with the start buttons into a topic, and
	// returns its id. A topic that is gone is notify.ErrNoTopic.
	PostStart(ctx context.Context, thread int64) (int64, error)
	DeleteMessage(ctx context.Context, messageID int64) error
}

// cardApart is the least time between two calls about a start message.
const cardApart = time.Second

const (
	// renameEvery is the least time between two renames of one topic. A
	// terminal can change faster than anyone reads its name.
	renameEvery = 10 * time.Second
	// settleFor is how long a terminal must read the same way before its
	// topic is renamed. A quick command in a shell is over before anyone
	// reads its name.
	settleFor = 3 * time.Second
	// createEvery is the least time between two creations, so that a start
	// with many terminals does not run into Telegram's limits.
	createEvery = time.Second
	// renameApart is the least time between two renames, of whichever
	// topics: a start that names topics another way renames every one.
	renameApart = time.Second
	// After a call that failed nothing is asked of Telegram for retryFirst,
	// and for twice as long after each failure that follows, up to retryMost.
	retryFirst = 2 * time.Second
	retryMost  = time.Minute
	// callTimeout is the time one call gets.
	callTimeout = 30 * time.Second
)

// Keeper keeps one topic for every terminal of the herdr window: it makes
// the topic when the terminal is seen, names it after what the terminal
// does, and deletes it when the terminal has ended.
//
// It is a herdr.TerminalObserver. What it hears only changes what it knows;
// Run does the work, one call to Telegram at a time.
//
// Deleting a topic cannot be undone, so a terminal counts as ended only when
// herdr said so, when a list of all terminals arrived without it, or when
// another terminal has its address. A stream that is lost ends nothing. For
// a terminal on another machine a list without it ends nothing either: the
// link to that machine may be down.
type Keeper struct {
	Bot   Bot
	Store *Store
	Host  string // names this machine in a topic's name
	Logf  func(format string, args ...any)
	Now   func() time.Time // time.Now unless set (for tests)
	// Setup, when set, sets the bot up for topics and returns the settings
	// it changed, each with what it was before;
	// (*notify.Telegram).EnableTopics is one. No call about a topic is made
	// before it has worked once. What it changed is remembered in the store.
	Setup func(ctx context.Context) (before map[string]bool, err error)
	// Starter, when set, keeps the start message: in the topic of a
	// terminal without an agent, the message with the buttons that start
	// one. Offers is the commands those buttons offer, one a line; empty
	// for none.
	Starter Starter
	Offers  string

	mu      sync.Mutex
	terms   map[string]herdr.Terminal // by ID: the terminals that are followed
	at      map[string]string         // terminal key -> the ID of the terminal there
	have    map[string]Topic          // by ID: the topics there are
	ended   map[string]bool           // by ID: terminals that have ended
	renamed map[string]time.Time      // by ID: when the topic was last renamed
	renames time.Time                 // when a topic, whichever, was last renamed
	since   map[string]time.Time      // by ID: since when the terminal reads as it does now
	refused map[string]time.Time      // by ID: Telegram refused a call about the topic; none before this
	warned  map[string]bool           // terminal keys and IDs a warning was logged for
	created time.Time                 // when a topic was last made
	hold    time.Time                 // nothing is asked of Telegram before this
	failed  int                       // calls that failed in a row
	unsaved bool                      // the store does not hold what have and before do
	ready   bool                      // the setup has worked
	// The start message: when a call about one was last made, before when
	// none is made after a failure, and how many failed in a row.
	carded    time.Time
	cardHold  time.Time
	cardFails int
	// before is what the settings of the bot were before a setup changed
	// them, in this run or an earlier one.
	before map[string]bool
	wake   chan struct{}
}

// Open returns a keeper that knows the topics its store holds.
func Open(bot Bot, store *Store, host string, logf func(format string, args ...any)) (*Keeper, error) {
	state, err := store.Load()
	if err != nil {
		return nil, err
	}
	k := &Keeper{
		Bot: bot, Store: store, Host: host, Logf: logf,
		terms: map[string]herdr.Terminal{}, at: map[string]string{}, have: map[string]Topic{},
		ended: map[string]bool{}, renamed: map[string]time.Time{}, refused: map[string]time.Time{},
		since: map[string]time.Time{}, warned: map[string]bool{},
		before: map[string]bool{}, wake: make(chan struct{}, 1),
	}
	maps.Copy(k.before, state.Before)
	for _, t := range state.Topics {
		k.have[t.ID] = t
		k.at[keyOf(t.ID)] = t.ID
	}
	return k, nil
}

// keyOf returns the terminal key of an ID: what stands before its "@".
func keyOf(id string) string {
	if i := strings.LastIndexByte(id, '@'); i >= 0 {
		return id[:i]
	}
	return id
}

func (k *Keeper) logf(format string, args ...any) {
	if k.Logf != nil {
		k.Logf(format, args...)
	}
}

func (k *Keeper) now() time.Time {
	if k.Now != nil {
		return k.Now()
	}
	return time.Now()
}

// nudge tells Run that there may be something to do.
func (k *Keeper) nudge() {
	select {
	case k.wake <- struct{}{}:
	default: // it has been told already
	}
}

// wanted reports whether a terminal gets a topic: a tab of the window, on
// this machine or on another one that herdr reaches.
func wanted(t herdr.Terminal) bool {
	return t.Window
}

// Listed takes every live terminal of a source. A terminal of that source
// on this machine that is known, from the stream or from the store, and not
// listed has ended.
func (k *Keeper) Listed(source string, all []herdr.Terminal) {
	k.mu.Lock()
	listed, lives := map[string]bool{}, map[string]bool{}
	for _, t := range all {
		listed[t.ID()], lives[t.Key()] = true, true
	}
	for _, id := range k.known() {
		if !strings.HasPrefix(id, source+"/") || listed[id] {
			continue
		}
		key := keyOf(id)
		switch machine := notify.Machine(strings.TrimPrefix(key, source+"/")); {
		case machine == "":
			k.ended[id] = true
		case !lives[key]: // else another terminal has its address: see ends it
			k.missed(id, machine)
		}
	}
	for _, t := range all {
		k.see(t)
	}
	k.mu.Unlock()
	k.nudge()
}

// missed logs, once each time it happens, that a terminal on another machine
// is in no list. hc lists the terminals of other machines; what it says of
// them while the link to their machine is down is not known, and a link that
// drops must not look like terminals that ended. k.mu is held.
func (k *Keeper) missed(id, machine string) {
	if k.warned[id] {
		return
	}
	k.warned[id] = true
	k.logf("topics: %s is not in herdr's list. Its topic stays, because the link to %s may be down and a deleted topic cannot be brought back", keyOf(id), machine)
}

// known returns the ID of every terminal that is followed or has a topic.
// k.mu is held.
func (k *Keeper) known() []string {
	ids := make([]string, 0, len(k.terms)+len(k.have))
	for id := range k.terms {
		ids = append(ids, id)
	}
	for id := range k.have {
		if _, also := k.terms[id]; !also {
			ids = append(ids, id)
		}
	}
	return ids
}

// Seen takes one terminal that is new or has changed.
func (k *Keeper) Seen(t herdr.Terminal) {
	k.mu.Lock()
	k.see(t)
	k.mu.Unlock()
	k.nudge()
}

// see records a terminal. k.mu is held.
func (k *Keeper) see(t herdr.Terminal) {
	key := t.Key()
	if t.Created == 0 {
		// Without it, the terminal cannot be told from the next one that
		// gets its address, and that one would inherit its topic.
		if !k.warned[key] {
			k.warned[key] = true
			k.logf("topics: %s gets no topic: herdr does not say when it was created", key)
		}
		return
	}
	id := t.ID()
	if prev, ok := k.at[key]; ok && prev != id {
		k.ended[prev] = true // the address belongs to another terminal now
	}
	if _, has := k.have[id]; !has && !wanted(t) {
		if _, followed := k.terms[id]; followed {
			// It was to get a topic and is no tab any more. A topic that is
			// being made for it right now goes the way of an ended one's.
			k.ended[id] = true
		} else {
			delete(k.at, key) // nobody with a topic lives here any more
		}
		return
	}
	if old, followed := k.terms[id]; !followed || Name(old, k.Host, true) != Name(t, k.Host, true) {
		k.since[id] = k.now()
	}
	k.at[key] = id
	k.terms[id] = t
	delete(k.ended, id)  // it lives: herdr may start a terminal again
	delete(k.warned, id) // and it is missed anew when it is next in no list
}

// Ended takes that the terminal at an address finished or was removed.
func (k *Keeper) Ended(source, address string) {
	k.mu.Lock()
	if id, ok := k.at[source+"/"+address]; ok {
		k.ended[id] = true
	}
	k.mu.Unlock()
	k.nudge()
}

// Lost takes that Telegram says a topic is gone: a message for it was
// refused. Someone deleted it. It is forgotten, and its terminal, when that
// lives, gets a new one.
func (k *Keeper) Lost(thread int64) {
	k.mu.Lock()
	for id, t := range k.have {
		if t.Thread == thread {
			k.gone(id)
		}
	}
	k.mu.Unlock()
	k.nudge()
}

// gone forgets the topic of a terminal, which is no more. k.mu is held.
func (k *Keeper) gone(id string) {
	k.logf("topics: the topic of %s is gone, so it is made again", keyOf(id))
	delete(k.have, id)
	delete(k.renamed, id)
	k.unsaved = true
}

// Thread returns the topic of the terminal that lives at an address now.
func (k *Keeper) Thread(source, address string) (int64, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	id, ok := k.at[source+"/"+address]
	if !ok || k.ended[id] {
		return 0, false
	}
	t, ok := k.have[id]
	return t.Thread, ok
}

// TerminalOf returns the terminal that lives in a topic now, as herdr last
// told of it. A topic whose terminal has ended, or has not been seen in
// this run, names none: nothing is asked of a terminal on the strength of
// what an earlier run remembered.
func (k *Keeper) TerminalOf(thread int64) (herdr.Terminal, bool) {
	if thread == 0 {
		return herdr.Terminal{}, false // the chat outside the topics
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	for id, topic := range k.have {
		if topic.Thread != thread || k.ended[id] {
			continue
		}
		t, followed := k.terms[id]
		return t, followed
	}
	return herdr.Terminal{}, false
}

// Run does what is due, one call at a time, until ctx ends.
func (k *Keeper) Run(ctx context.Context) {
	for ctx.Err() == nil {
		did, wait := k.step(ctx)
		if did {
			continue
		}
		var timer <-chan time.Time
		if wait > 0 {
			timer = time.After(wait)
		}
		select {
		case <-ctx.Done():
			return
		case <-k.wake:
		case <-timer:
		}
	}
}

// job is one call to Telegram.
type job struct {
	kind   string          // jobSetup, jobDelete, jobCreate, jobRename, jobCard or jobUncard
	id     string          // the terminal
	thread int64           // its topic; what a creation returned
	name   string          // the name to give
	before map[string]bool // what a setup changed, each with what it was
	card   int64           // the start message: the one to delete, or what posting one returned
	offers string          // the commands a start message offers
}

const (
	jobSetup  = "setup"
	jobDelete = "delete"
	jobCreate = "create"
	jobRename = "rename"
	jobCard   = "start message"
	jobUncard = "removal of the start message"
)

// what says what a job is, for the log.
func (j *job) what() string {
	if j.kind == jobSetup {
		return "setting the bot up for topics"
	}
	return j.kind + " for " + keyOf(j.id)
}

// step does at most one thing that is due. It reports whether it did, and
// otherwise in how long something will be due; 0 when nothing is in sight.
func (k *Keeper) step(ctx context.Context) (did bool, wait time.Duration) {
	k.mu.Lock()
	now := k.now()
	if left := k.hold.Sub(now); left > 0 {
		k.mu.Unlock()
		return false, left
	}
	j, wait := k.next(now)
	k.mu.Unlock()
	if j == nil {
		return false, wait
	}
	err := k.do(ctx, j)
	if err != nil && ctx.Err() != nil {
		return false, 0 // cut short by the end of the run: no failure, and nothing to wait for
	}
	k.mu.Lock()
	k.done(j, err, k.now())
	state := State{Before: maps.Clone(k.before)}
	if k.unsaved {
		for _, t := range k.have {
			state.Topics = append(state.Topics, t)
		}
	}
	unsaved := k.unsaved
	k.mu.Unlock()
	if unsaved {
		k.save(state)
	}
	return true, 0
}

// save writes the state to the store. A keeper that cannot save goes on
// with what it knows, and saves with the next change.
func (k *Keeper) save(state State) {
	err := k.Store.Save(state)
	if err != nil {
		k.logf("topics: not saved, so a restart now would not find every topic: %v", err)
	}
	k.mu.Lock()
	k.unsaved = err != nil
	k.mu.Unlock()
}

// do makes the call of a job.
func (k *Keeper) do(ctx context.Context, j *job) error {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	switch j.kind {
	case jobSetup:
		before, err := k.Setup(ctx)
		j.before = before
		return err
	case jobDelete:
		return k.Bot.DeleteTopic(ctx, j.thread)
	case jobCreate:
		thread, err := k.Bot.CreateTopic(ctx, j.name)
		j.thread = thread
		return err
	case jobCard:
		card, err := k.Starter.PostStart(ctx, j.thread)
		j.card = card
		return err
	case jobUncard:
		return k.Starter.DeleteMessage(ctx, j.card)
	default:
		return k.Bot.RenameTopic(ctx, j.thread, j.name)
	}
}

// next returns the job that is due now: the setup before everything, then a
// deletion before a creation before a rename, and a start message after all
// of them. Without one it returns in how long one will be due, 0 when none
// is in sight. k.mu is held.
func (k *Keeper) next(now time.Time) (*job, time.Duration) {
	if k.Setup != nil && !k.ready {
		return &job{kind: jobSetup}, 0
	}
	remove, removeIn := k.deletion(now)
	if remove != nil {
		return remove, 0
	}
	create, createIn := k.creation(now)
	if create != nil {
		return create, 0
	}
	rename, renameIn := k.rename(now)
	if rename != nil {
		return rename, 0
	}
	card, cardIn := k.card(now)
	if card != nil {
		return card, 0
	}
	return nil, sooner(sooner(sooner(removeIn, createIn), renameIn), cardIn)
}

// offered reports whether the topic of a terminal is to have the start
// message: something is offered, no agent runs in the terminal, and a start
// may act on it. k.mu is held.
func (k *Keeper) offered(t herdr.Terminal) bool {
	return k.Offers != "" && t.App == "" && t.State == "" && k.Starter.Starts(t.Address)
}

// card returns the next call about a start message. The topic of a terminal
// without an agent would be empty, with nothing in it to tap: it gets the
// message with the start buttons, once the terminal has read the same way
// for settleFor. The message goes when an agent runs there, and when it
// offers other commands than there are now. Nothing is done about the
// message of a terminal that has ended, whose topic goes with all that is
// in it, or of one that this run has not seen. Without a call that is due
// it returns in how long one will be. k.mu is held.
func (k *Keeper) card(now time.Time) (*job, time.Duration) {
	if k.Starter == nil {
		return nil, 0
	}
	var post, remove []string
	var soonest time.Duration
	for id, topic := range k.have {
		t, followed := k.terms[id]
		if !followed || k.ended[id] {
			continue
		}
		switch wants := k.offered(t); {
		case topic.Card != 0 && (!wants || topic.Offers != k.Offers):
			remove = append(remove, id)
		case topic.Card != 0 || !wants:
		case settleFor > now.Sub(k.since[id]):
			soonest = sooner(soonest, settleFor-now.Sub(k.since[id]))
		default:
			post = append(post, id)
		}
	}
	if len(post)+len(remove) == 0 {
		return nil, soonest
	}
	if left := max(cardApart-now.Sub(k.carded), k.cardHold.Sub(now)); left > 0 {
		return nil, sooner(soonest, left)
	}
	if len(remove) > 0 {
		id := slices.Min(remove)
		return &job{kind: jobUncard, id: id, thread: k.have[id].Thread, card: k.have[id].Card}, 0
	}
	id := slices.Min(post)
	return &job{kind: jobCard, id: id, thread: k.have[id].Thread, offers: k.Offers}, 0
}

// cardDone records what became of a call about a start message. The message
// is a convenience: whatever goes wrong with it holds back only the calls
// about start messages, never those about the topics. k.mu is held.
func (k *Keeper) cardDone(j *job, err error, now time.Time) {
	k.carded = now
	topic, has := k.have[j.id]
	// A topic that was lost and made again while the call ran is another
	// topic: the message of the call is not its message.
	same := has && topic.Thread == j.thread && (j.kind == jobCard || topic.Card == j.card)
	var refusal *notify.Rejected
	switch {
	case err == nil:
		k.cardFails = 0
		k.setCard(j, same)
	case j.kind == jobCard && errors.Is(err, notify.ErrNoTopic):
		if same {
			k.gone(j.id)
		}
	case j.kind == jobUncard && errors.As(err, &refusal):
		// Telegram deletes a message for a bot only for a while after it was
		// sent. Its buttons check the terminal before they act, so one that
		// stays does no harm.
		k.logf("topics: Telegram refused the %s for %s, so it stays where it is: %v", j.kind, keyOf(j.id), err)
		k.setCard(j, same)
	default:
		pause := k.cardPause(err)
		k.cardHold = now.Add(pause)
		k.logf("topics: the %s for %s failed, trying again in %s: %v", j.kind, keyOf(j.id), pause, err)
	}
}

// setCard records the start message a topic has after a call: the one that
// was posted, or none. k.mu is held.
func (k *Keeper) setCard(j *job, same bool) {
	if !same {
		return
	}
	topic := k.have[j.id]
	topic.Card, topic.Offers = 0, ""
	if j.kind == jobCard {
		topic.Card, topic.Offers = j.card, j.offers
	}
	k.have[j.id] = topic
	k.unsaved = true
}

// cardPause returns how long no call about a start message is made after
// one that failed: as long as Telegram says when it refused for sending too
// much, retryMost after another refusal, else longer with every failure in
// a row. k.mu is held.
func (k *Keeper) cardPause(err error) time.Duration {
	var limit *notify.RateLimited
	var refusal *notify.Rejected
	switch {
	case errors.As(err, &limit):
		return limit.After
	case errors.As(err, &refusal):
		return retryMost
	}
	pause := retryMost
	if k.cardFails < 6 { // as in wait
		pause = min(retryFirst<<k.cardFails, retryMost)
	}
	k.cardFails++
	return pause
}

// sooner returns the shorter of two waits, where 0 is no wait at all.
func sooner(a, b time.Duration) time.Duration {
	switch {
	case a <= 0:
		return b
	case b <= 0:
		return a
	}
	return min(a, b)
}

// deletion returns the deletion of the topic of a terminal that has ended.
// An ended terminal without a topic is forgotten here and nowhere else: one
// whose topic is being made keeps its mark until the topic is there to be
// deleted. Without a deletion that is due it returns in how long one will
// be. k.mu is held.
func (k *Keeper) deletion(now time.Time) (*job, time.Duration) {
	var due []string
	var soonest time.Duration
	for id := range k.ended {
		if _, has := k.have[id]; !has {
			k.forget(id)
			continue
		}
		if left := k.refused[id].Sub(now); left > 0 {
			soonest = sooner(soonest, left)
			continue
		}
		due = append(due, id)
	}
	if len(due) == 0 {
		return nil, soonest
	}
	id := slices.Min(due)
	return &job{kind: jobDelete, id: id, thread: k.have[id].Thread}, 0
}

// forget drops everything about a terminal. k.mu is held.
func (k *Keeper) forget(id string) {
	if key := keyOf(id); k.at[key] == id {
		delete(k.at, key)
	}
	delete(k.terms, id)
	delete(k.ended, id)
	delete(k.renamed, id)
	delete(k.refused, id)
	delete(k.since, id)
	delete(k.have, id)
}

// creation returns the creation of a topic for a terminal that has none, in
// the order of their places, or in how long the next one may be made.
// k.mu is held.
func (k *Keeper) creation(now time.Time) (*job, time.Duration) {
	var without []herdr.Terminal
	for id, t := range k.terms {
		// An ended terminal without a topic is not among them: the search
		// for a deletion, which comes first, has forgotten it.
		if _, has := k.have[id]; !has {
			without = append(without, t)
		}
	}
	if len(without) == 0 {
		return nil, 0
	}
	if left := createEvery - now.Sub(k.created); left > 0 {
		return nil, left
	}
	first := slices.MinFunc(without, func(a, b herdr.Terminal) int {
		return cmp.Or(cmp.Compare(a.Where, b.Where), cmp.Compare(a.Address, b.Address), cmp.Compare(a.Created, b.Created))
	})
	return &job{kind: jobCreate, id: first.ID(), name: k.name(first)}, 0
}

// name returns the name for a terminal's topic. Its address is part of it
// only while another terminal that is followed would read the same without.
// One that has ended counts until its topic is gone. k.mu is held.
func (k *Keeper) name(t herdr.Terminal) string {
	twin := Twin(t, k.Host)
	for other, o := range k.terms {
		if other != t.ID() && Twin(o, k.Host) == twin {
			return Name(t, k.Host, true)
		}
	}
	return Name(t, k.Host, false)
}

// rename returns the rename of a topic whose terminal reads differently by
// now and has done so for a while, or in how long the next one may be
// renamed. k.mu is held.
func (k *Keeper) rename(now time.Time) (*job, time.Duration) {
	var due []string
	var soonest time.Duration
	for id, t := range k.terms {
		topic, has := k.have[id]
		// The topic of an ended terminal is not renamed either: its deletion
		// comes first, and when Telegram refused that, the topic waits.
		if !has || topic.Name == k.name(t) {
			continue
		}
		left := max(renameEvery-now.Sub(k.renamed[id]), settleFor-now.Sub(k.since[id]), k.refused[id].Sub(now))
		if left > 0 {
			soonest = sooner(soonest, left)
			continue
		}
		due = append(due, id)
	}
	if len(due) == 0 {
		return nil, soonest
	}
	if left := renameApart - now.Sub(k.renames); left > 0 {
		return nil, left
	}
	id := slices.Min(due)
	return &job{kind: jobRename, id: id, thread: k.have[id].Thread, name: k.name(k.terms[id])}, 0
}

// done records what became of a job. k.mu is held.
func (k *Keeper) done(j *job, err error, now time.Time) {
	if j.kind == jobCard || j.kind == jobUncard {
		k.cardDone(j, err, now)
		return
	}
	gone := errors.Is(err, notify.ErrNoTopic)
	var refusal *notify.Rejected
	switch {
	case err == nil, gone && j.kind == jobDelete:
		k.failed = 0
		k.succeeded(j, now)
	case gone:
		// Someone deleted the topic by hand. Its terminal lives, so it gets
		// a new one.
		k.gone(j.id)
	case errors.As(err, &refusal) && (j.kind == jobRename || j.kind == jobDelete):
		// Telegram has something against this call about this topic. The
		// other topics do not wait for it. A refused creation or setup is
		// another matter: there it is the chat that takes no topic.
		k.refused[j.id] = now.Add(retryMost)
		k.logf("topics: Telegram refused to %s the topic of %s, trying again in %s: %v", j.kind, keyOf(j.id), retryMost, err)
	default:
		k.wait(j, err, now)
	}
}

// succeeded records a call that Telegram took. k.mu is held.
func (k *Keeper) succeeded(j *job, now time.Time) {
	k.unsaved = true
	switch j.kind {
	case jobSetup:
		k.ready = true
		for _, name := range slices.Sorted(maps.Keys(j.before)) {
			// What it was before herdr-push first changed it is what counts.
			if _, known := k.before[name]; !known {
				k.before[name] = j.before[name]
			}
			k.logf("topics: set %s of the bot; `herdr-push topics clear` sets it back to %v", name, k.before[name])
		}
	case jobDelete:
		ended := k.ended[j.id]
		delete(k.have, j.id)
		delete(k.renamed, j.id)
		if ended {
			k.forget(j.id)
		}
	case jobCreate:
		k.have[j.id] = Topic{ID: j.id, Thread: j.thread, Name: j.name}
		k.created = now
	default:
		t := k.have[j.id]
		t.Name = j.name
		k.have[j.id] = t
		k.renamed[j.id], k.renames = now, now
	}
}

// wait records a call that failed, and holds every call back for a while:
// as long as Telegram says when it refused for sending too much, else longer
// with every failure in a row. k.mu is held.
func (k *Keeper) wait(j *job, err error, now time.Time) {
	var refusal *notify.RateLimited
	if errors.As(err, &refusal) {
		k.hold = now.Add(refusal.After)
		k.logf("topics: %s has to wait %s: %v", j.what(), refusal.After, err)
		return
	}
	pause := retryMost
	if k.failed < 6 { // retryFirst << 5 is the last that is under retryMost
		pause = min(retryFirst<<k.failed, retryMost)
	}
	k.failed++
	k.hold = now.Add(pause)
	k.logf("topics: %s failed, trying again in %s: %v", j.what(), pause, err)
}
