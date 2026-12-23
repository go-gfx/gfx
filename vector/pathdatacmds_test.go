// Copyright (c) 2026, the go-gfx/gfx authors
// All rights reserved.
//
// Use of this source code is governed by a BSD-3-Clause license that can be
// found in the LICENSE file at the root of this repository.

package vector

import (
	"testing"

	"github.com/go-gfx/gfx/geometry"
)

// Every command of the path data is parsed by this package, in absolute and
// relative form and repeated, and refused when its operands are cut short.
func TestParseDataEveryCommand(t *testing.T) {
	id := geometry.Identity()
	for _, d := range []string{
		"M0 0 L1 1 2 2 l1 1 H5 h1 V5 v1 Z",
		"M0 0 C1 1 2 2 3 3 4 4 5 5 6 6 c1 1 2 2 3 3 S1 1 2 2 s1 1 2 2",
		"M0 0 Q1 1 2 2 3 3 4 4 q1 1 2 2 T5 5 t1 1 6 6",
		"M0 0 A5 5 0 0 1 10 0 a5 5 0 1 0 10 0 10 10 0 0 1 5 5",
		"m1 1 2 2 3 3",
	} {
		if _, ok := ParseData(d, id); !ok {
			t.Errorf("ParseData(%q) refused", d)
		}
	}
	for _, d := range []string{
		"M0 0 L1", "M0 0 H", "M0 0 V", "M0 0 C1 1 2 2 3", "M0 0 S1 1 2",
		"M0 0 Q1 1 2", "M0 0 T1", "M0 0 A5 5 0 0 1 10", "M0", "M0 0 L1 1 2",
		"L1 1", "H1", "V1", "C1 1 2 2 3 3", "S1 1 2 2", "Q1 1 2 2", "T1 1", "A1 1 0 0 0 1 1",
	} {
		if _, ok := ParseData(d, id); ok {
			t.Errorf("ParseData(%q) accepted", d)
		}
	}
}
