package efficientprop

import (
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// On a front read at the head (Base) a refresh's head read is one multicall, and the samples that follow it (the
// pinned read, the print's life, the window) are three more requests. What the samples price is the listing's state at
// the head, and that state is what the head read returns: the door's view (the word, the depth, the tip cap, the
// flags), the pool's balances, the sides' tops, the front's clock, and the words the rung boundaries are read from
// (the board, the controls, the implementation, the settings). A ladder is sampled over its window, from the block to
// the last second a fill quoted from it lands (Extra.ValidUntil), and keeps the least output of every size over it. So
// where a refresh finds all of that unchanged and its fill would still land inside that window, the ladder it
// would sample stands, and the refresh returns it after the one request of the head read.
//
// The decision is holdDecision, a pure function of the held state and the fresh read; the tracker keeps the held
// state (holds) and does the reads.

// holdMargin is how many seconds before a held state's window ends the listing is sampled again, so a fresh state
// takes its place before the held one stops being quotable: one refresh interval.
const holdMargin = uint64(refreshEvery / time.Second)

// holdReason is why a refresh keeps a held state or samples again.
type holdReason uint8

const (
	// holdKept: the head read is the held state's and its window is not near its end.
	holdKept holdReason = iota
	// holdNone: nothing is held for the listing at the state it was given.
	holdNone
	// holdMoved: the head read differs from the held state's (its key), or the head is behind the held block.
	holdMoved
	// holdWindowEnd: the window ends within the allowance and the margin.
	holdWindowEnd
)

func (r holdReason) String() string {
	return [...]string{"kept", "none", "moved", "windowEnd"}[r]
}

// heldState is what a listing's refresh sampled, kept for the refreshes that find its head read unchanged.
type heldState struct {
	// key is the head read the state was sampled from (headKey)
	key string
	// block and timestamp are the state's own, as returned: the state the pool service passes back is this one
	block     uint64
	timestamp int64
	// validUntil and allowance are the state's Extra.ValidUntil and Extra.Allowance, seconds
	validUntil, allowance uint64
	// desk and extra and reserves are the state's priced result
	desk     uint32
	extra    string
	reserves []string
}

// holdDecision is whether a refresh at head block block, in second now, with head read key, keeps held (nil: none
// held) or samples again. The state the pool service passed in must be the held one (block and timestamp), the head's
// block not behind it, the head read the same, and a fill landing now plus allowance plus holdMargin still inside the
// window.
func holdDecision(held *heldState, stateBlock uint64, stateTimestamp int64, key string, block, now uint64) holdReason {
	switch {
	case held == nil || held.block != stateBlock || held.timestamp != stateTimestamp:
		return holdNone
	case held.key != key || block < held.block:
		return holdMoved
	case now+held.allowance+holdMargin > held.validUntil:
		return holdWindowEnd
	}
	return holdKept
}

// holds are the held states of a front's listings read at the head, by the listing's door address.
type holds struct {
	mu sync.Mutex
	by map[string]*heldState
}

func newHolds() *holds { return &holds{by: map[string]*heldState{}} }

func (h *holds) get(door string) *heldState {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.by[door]
}

func (h *holds) set(door string, s *heldState) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s == nil {
		delete(h.by, door)
		return
	}
	h.by[door] = s
}

// headKey is a canonical string of what a head read answered, the block aside. Two reads with one key priced the same
// listing state: nothing the samples read that the head read does not return can differ, on a listing that reads no
// price print (see holdable).
func headKey(h headRead) string {
	var b strings.Builder
	num := func(n *big.Int) {
		if n == nil {
			b.WriteString("-,")
			return
		}
		b.WriteString(n.String())
		b.WriteByte(',')
	}
	v := h.view.View
	num(v.PairWord)
	fmt.Fprintf(&b, "%s,%s,%s,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,%d,", v.Token0, v.Token1, v.Pool, v.BaseIndex,
		v.QuoteIndex, v.Flags, v.KeyEpoch, v.Desk, v.WordIndex, v.Scopes, v.FenceBidPpm, v.FenceAskPpm, v.TipCap,
		v.ConfMul, v.CreditMode)
	num(v.BidFillMs)
	num(v.AskFillMs)
	num(v.Ticket)
	num(v.Word)
	for _, d := range v.Depth {
		num(d)
	}
	b.WriteByte('|')
	for _, n := range h.balances {
		num(n)
	}
	for _, t := range h.tops {
		num(t.FillableAmountIn)
		num(t.AmountOut)
	}
	c := h.clock
	for _, n := range []*big.Int{c.MaxLeadMs, c.MaxTtlMs, c.PullLeadMs, c.AgeSlackMs, c.ClockMode, c.ClockBlock,
		c.ClockMs} {
		num(n)
	}
	b.WriteByte('|')
	r := h.rungs
	fmt.Fprintf(&b, "%t,%s,", r.ok, common.Address(r.implementation))
	num(r.board[0])
	num(r.board[1])
	num(r.controls)
	num(r.settings)
	fmt.Fprintf(&b, "|%t,%v", h.fee, h.result)
	return b.String()
}

// holdable is whether a listing's state may be held on its head read: one the samples price from the head read's
// words alone. A listing that reads a price print (PRINT or SESSION, an asset-module pair) is priced from the print
// too, which the head read does not return and which a post can replace between two refreshes, so it is sampled
// every refresh. So is one whose front's words are not read with the head (the controls and the implementation then
// come from the pinned read), one with a credit mode, one bound to a guarded source, and one with no ladder.
func holdable(h headRead, e Extra, guarded bool, view DoorView) bool {
	return h.rungs.ok && !e.Print && !printed(view.Scopes) && !guarded && e.CreditMode == 0 && e.Credit == nil &&
		!e.Builder && e.ValidUntil != 0
}
