package efficientprop

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/entity"
	"github.com/KyberNetwork/kyberswap-dex-lib/pkg/source/pool"
)

func TestHoldDecision(t *testing.T) {
	held := &heldState{key: "k", block: 100, timestamp: 1000, validUntil: 1011, allowance: 1}
	// the window's last refresh that keeps: now + allowance + margin == validUntil
	last := held.validUntil - held.allowance - holdMargin
	for _, c := range []struct {
		name  string
		held  *heldState
		block uint64
		ts    int64
		key   string
		head  uint64
		now   uint64
		want  holdReason
	}{
		{"nothing held", nil, 100, 1000, "k", 101, 1001, holdNone},
		{"the state is not the held one: block", held, 99, 1000, "k", 101, 1001, holdNone},
		{"the state is not the held one: time", held, 100, 999, "k", 101, 1001, holdNone},
		{"unchanged, later head", held, 100, 1000, "k", 105, 1002, holdKept},
		{"unchanged, same head", held, 100, 1000, "k", 100, 1001, holdKept},
		{"a word moved", held, 100, 1000, "k2", 101, 1001, holdMoved},
		{"the head is behind the held block", held, 100, 1000, "k", 99, 1001, holdMoved},
		{"the last second that keeps", held, 100, 1000, "k", 101, last, holdKept},
		{"a second later the window is near its end", held, 100, 1000, "k", 101, last + 1, holdWindowEnd},
		{"past the window", held, 100, 1000, "k", 101, 1020, holdWindowEnd},
		{"a changed key wins over a window end", held, 100, 1000, "k2", 101, 1020, holdMoved},
	} {
		assert.Equal(t, c.want, holdDecision(c.held, c.block, c.ts, c.key, c.head, c.now), c.name)
	}
}

func TestHeadKeyFollowsEveryWordOfTheHeadRead(t *testing.T) {
	base := func() headRead {
		z := func() *big.Int { return big.NewInt(1) }
		return headRead{view: doorViewOut{View: zeroView()}, balances: [2]*big.Int{z(), z()},
			tops: [2]fillableOut{{z(), z()}, {z(), z()}},
			clock: frontClock{MaxLeadMs: z(), MaxTtlMs: z(), PullLeadMs: z(), AgeSlackMs: z(), ClockMode: z(),
				ClockBlock: z(), ClockMs: z()},
			rungs:  rungRead{board: [2]*big.Int{z(), z()}, controls: z(), settings: z(), ok: true},
			result: []bool{true, true}, block: big.NewInt(7)}
	}
	key := headKey(base())
	other := base()
	other.block = big.NewInt(8)
	assert.Equal(t, key, headKey(other), "the block is no part of the key")
	for name, mutate := range map[string]func(h *headRead){
		"word":            func(h *headRead) { h.view.View.Word = big.NewInt(9) },
		"depth":           func(h *headRead) { h.view.View.Depth[2] = big.NewInt(9) },
		"tip cap":         func(h *headRead) { h.view.View.TipCap = 9 },
		"flags":           func(h *headRead) { h.view.View.Flags = 9 },
		"balance":         func(h *headRead) { h.balances[1] = big.NewInt(9) },
		"top":             func(h *headRead) { h.tops[0].FillableAmountIn = big.NewInt(9) },
		"top output":      func(h *headRead) { h.tops[1].AmountOut = big.NewInt(9) },
		"clock":           func(h *headRead) { h.clock.MaxTtlMs = big.NewInt(9) },
		"board":           func(h *headRead) { h.rungs.board[0] = big.NewInt(9) },
		"controls":        func(h *headRead) { h.rungs.controls = big.NewInt(9) },
		"settings":        func(h *headRead) { h.rungs.settings = big.NewInt(9) },
		"implementation":  func(h *headRead) { h.rungs.implementation = common.Address{1} },
		"fee":             func(h *headRead) { h.fee = true },
		"a call reverted": func(h *headRead) { h.result[1] = false },
	} {
		h := base()
		mutate(&h)
		assert.NotEqual(t, key, headKey(h), name)
	}
}

// refreshOn is one refresh of p on tracker tr, and the HTTP requests and eth_call it cost the node.
func refreshOn(t *testing.T, n *node, tr *PoolTracker, p entity.Pool) (entity.Pool, int, int) {
	t.Helper()
	httpBefore, callsBefore := n.httpCount(), n.requestCounts()["eth_call"]
	got, err := tr.GetNewPoolState(context.Background(), p, pool.GetNewPoolStateParams{})
	require.NoError(t, err)
	return got, n.httpCount() - httpBefore, n.requestCounts()["eth_call"] - callsBefore
}

// A refresh of a listing read at the head whose head read has not changed makes the one request of that read; a changed
// word, a changed pool balance, or a window near its end samples it again.
func TestHeadReadHoldsAnUnchangedListing(t *testing.T) {
	chain, _ := rungChain()
	n := chain.node(t, 1234)
	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	p := listed(t, n)

	p1, sampled, sampledCalls := refreshOn(t, n, tr, p)
	e1 := extraOf(t, p1)
	require.NotEmpty(t, e1.Ladders[0])
	require.NotEmpty(t, e1.Ladders[1])
	assert.GreaterOrEqual(t, sampled, 3, "a sampling refresh: the head read, the pinned read and the window")
	t.Logf("a sampling refresh: %d HTTP requests, %d eth_call", sampled, sampledCalls)

	p2, held, heldCalls := refreshOn(t, n, tr, p1)
	assert.Equal(t, 1, held, "an unchanged head read: one request")
	assert.Equal(t, 1, heldCalls)
	t.Logf("a held refresh: %d HTTP request, %d eth_call", held, heldCalls)
	e2 := extraOf(t, p2)
	assert.Equal(t, p1.BlockNumber, p2.BlockNumber, "the state is the sampled one")
	assert.Equal(t, p1.Timestamp, p2.Timestamp)
	assert.Equal(t, p1.Reserves, p2.Reserves)
	assert.Equal(t, e1.Ladders, e2.Ladders)
	assert.Equal(t, e1.ValidUntil, e2.ValidUntil)
	assert.Equal(t, time.Now().Unix(), e2.CheckedAt, "found standing now")
	assert.Equal(t, tr.now().Unix()+1, tr.NextUpdateAt(p2), "the next refresh runs from the check")
	// and again
	p3, held, _ := refreshOn(t, n, tr, p2)
	assert.Equal(t, 1, held)
	assert.Equal(t, p1.Timestamp, p3.Timestamp)

	// the maker's word changes: sampled again
	chain.listings[1].view.Word = new(big.Int).Add(chain.listings[1].view.Word, big.NewInt(1))
	p4, again, _ := refreshOn(t, n, tr, p3)
	assert.GreaterOrEqual(t, again, 3, "a changed word samples again: the head read, the pinned read and the window")
	t.Logf("a refresh that samples again: %d HTTP requests", again)
	assert.Zero(t, extraOf(t, p4).CheckedAt, "a sampled state is not a held one")
	_, held, _ = refreshOn(t, n, tr, p4)
	assert.Equal(t, 1, held, "and holds again")

	// the pool's balance changes
	chain.balances[[2]common.Address{testWETH, testPoolA}] = big.NewInt(8e18)
	p5, again, _ := refreshOn(t, n, tr, p4)
	assert.GreaterOrEqual(t, again, 3, "a changed balance samples again")

	// the window's end nears
	tr.now = func() time.Time { return time.Now().Add(maxAge) }
	_, again, _ = refreshOn(t, n, tr, p5)
	assert.GreaterOrEqual(t, again, 3, "near its window's end the state is sampled again")
}

// A listing that reads a price print is sampled at every refresh: its print is not in the head read.
func TestHeadReadHoldsNoPrintListing(t *testing.T) {
	chain, _ := rungChain()
	// a PRINT listing: scopes bits 1-2 zero reads a print, which the fake chain's source answers
	chain.listings[1].view.Scopes = 0
	n := chain.node(t, 1234)
	tr, err := NewPoolTracker(testConfig(), n.client())
	require.NoError(t, err)
	p, _, _ := refreshOn(t, n, tr, listed(t, n))
	if len(extraOf(t, p).Ladders[0]) == 0 {
		t.Skip("the fake chain does not quote this print listing")
	}
	_, requests, _ := refreshOn(t, n, tr, p)
	assert.Greater(t, requests, 1, "a print listing is not held")
}
