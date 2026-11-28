package efficientprop

import (
	"math/big"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

// keptByTheCut is the sizes the review's proposed cut (KYBER-REVIEW F3) would keep of a side's grid, edges the side's
// read rung boundaries: every size outside the first and last boundary, and inside them the boundaries, the middles
// (withEdges) and any size in extra (the minimum fill, the top). Measurement only: nothing in the tracker uses it.
func keptByTheCut(sizes, edges []*big.Int, extra ...*big.Int) (kept []*big.Int) {
	if len(edges) < 2 {
		return sizes
	}
	keep := map[string]bool{}
	for _, s := range withEdges(nil, edges) {
		keep[s.String()] = true
	}
	for _, s := range extra {
		keep[s.String()] = true
	}
	lo, hi := edges[0], edges[len(edges)-1]
	for _, s := range sizes {
		if s.Cmp(lo) <= 0 || s.Cmp(hi) >= 0 || keep[s.String()] {
			kept = append(kept, s)
		}
	}
	return kept
}

// F3, measured and changed nothing: the sizes a side is asked at on a head read, as the code builds them today, and
// what the cut would leave. A side of one to ten rungs, the grid of the refresh after a first one (bookGrid).
func TestMeasureSizesPerSide(t *testing.T) {
	// the rungs' span moves with the side's size exponent (the amount a size unit of the depth post is): the cut can
	// drop only the grid's sizes that fall between the first and the last boundary, so each span is measured
	for _, exp := range []uint{0, 1, 2, 3} {
		for _, rungs := range []int{3, 10} {
			b := &fakeBook{sizeExp: exp, unitExp: 4, nonce: 6, tag: 6, price: new(big.Int).Mul(big.NewInt(3_000), pow10(24))}
			for j := 1; j <= rungs; j++ {
				b.sizes = append(b.sizes, uint64(1_000*j))
				b.offsets = append(b.offsets, uint64(100*(j-1)))
			}
			edges := b.edges()
			require.Len(t, edges, rungs)
			first := bookGrid(b, nil, true)
			prev := bookLadder(b, first)
			second := bookGrid(b, prev, true)
			top := b.top()
			_, v, r := b.seen()
			kept := keptByTheCut(second, edges, append(minSizes(v, 1, r, Point{}), top)...)
			t.Logf("size exponent %d, %2d rungs: first refresh %d sizes, next refresh %d (shared grid alone %d); "+
				"the cut leaves %d", exp, rungs, len(first), len(second), len(bookGrid(b, prev, false)), len(kept))
		}
	}
}

// F3 on the Ethereum builder fixture (rungChain's listing: 3 and 2 rungs): the sizes the door is asked at in a head
// read, and the door quotes the read makes over its blocks, with and without the sizes the cut drops. The fake node
// reports no gas per call: the counts are the measure.
func TestMeasureDoorQuotesPerRead(t *testing.T) {
	_, edges := rungChain()
	chain := rungEthChain(false)
	n := builderNode(t, chain, 1234)
	st := newStateServer(t)
	st.set(slotAfter(n.time), 1235, map[common.Address]*big.Int{testCellA: deskSlot0(1235, false)})
	cfg := ethConfig(st.URL)
	p := ethListed(t, n, cfg)
	before := len(n.calls())
	ethTrack(t, n, cfg, p)

	var total int
	var asked [2]map[string]bool
	asked[0], asked[1] = map[string]bool{}, map[string]bool{}
	var quotes [2][]*big.Int
	for _, c := range n.calls()[before:] {
		m, err := doorABI.MethodById(c.data)
		if len(c.data) < 4 || err != nil || m.Name != "quote" {
			continue
		}
		args, err := m.Inputs.Unpack(c.data[4:])
		require.NoError(t, err)
		dir := 0
		if args[0] == any(testUSDC) {
			dir = 1
		}
		total++
		size := args[2].(*big.Int)
		asked[dir][size.String()] = true
		quotes[dir] = append(quotes[dir], size)
	}
	var dropped [2]map[string]bool
	left := 0
	for dir := range 2 {
		var all []*big.Int
		for s := range asked[dir] {
			v, _ := new(big.Int).SetString(s, 10)
			all = append(all, v)
		}
		sortBig(all)
		kept := map[string]bool{}
		for _, s := range keptByTheCut(all, edges[dir]) {
			kept[s.String()] = true
		}
		dropped[dir] = map[string]bool{}
		for s := range asked[dir] {
			if !kept[s] {
				dropped[dir][s] = true
			}
		}
		for _, s := range quotes[dir] {
			if !dropped[dir][s.String()] {
				left++
			}
		}
	}
	t.Logf("Ethereum fixture, first refresh: %d sizes on side 0 and %d on side 1 (distinct), %d door quotes in all; "+
		"the cut would drop %d and %d sizes and leave %d door quotes", len(asked[0]), len(asked[1]), total,
		len(dropped[0]), len(dropped[1]), left)
}

func sortBig(a []*big.Int) {
	sort.Slice(a, func(i, j int) bool { return a[i].Cmp(a[j]) < 0 })
}
