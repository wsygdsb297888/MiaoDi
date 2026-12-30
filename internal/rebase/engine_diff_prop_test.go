package rebase

import (
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"
)

// referenceComputeDiff 独立的按 utf8.DecodeRune 步进参考实现，返回原 newTxt 的切片（不重编码字节）。
func referenceComputeDiff(oldTxt, newTxt string) (delCnt int, addTxt string) {
	po, pn := 0, 0
	for po < len(oldTxt) && pn < len(newTxt) {
		ro, so := utf8.DecodeRuneInString(oldTxt[po:])
		rn, sn := utf8.DecodeRuneInString(newTxt[pn:])
		if ro != rn {
			break
		}
		po += so
		pn += sn
	}
	return utf8.RuneCountInString(oldTxt[po:]), newTxt[pn:]
}

func computeDiffOracle(t *testing.T, oldTxt, newTxt string, fn func(string, string) (int, string)) {
	t.Helper()
	wDel, wAdd := referenceComputeDiff(oldTxt, newTxt)
	gDel, gAdd := fn(oldTxt, newTxt)
	if gDel != wDel || gAdd != wAdd {
		t.Fatalf("ComputeDiff(%q, %q) = (%d, %q)，期望 (%d, %q)",
			TruncateRunes(oldTxt, 40), TruncateRunes(newTxt, 40), gDel, gAdd, wDel, wAdd)
	}
}

func TestComputeDiffDifferential(t *testing.T) {
	corpus := []string{
		"", "a", "b", "中", "世", "喵", "咪", "🐱", "🐶", "，你好", "。世界",
		"hello world", "你好世界abc", "，。！？；：…—～\"'‘’“”",
	}
	for _, a := range corpus {
		for _, b := range corpus {
			computeDiffOracle(t, a, b, ComputeDiff)
			computeDiffOracle(t, a+b, b+a, ComputeDiff)
		}
	}

	// 块边界 256 字节对齐专项：差异落在 255/256/257/511/512 等位置与多字节字符内部
	unit := strings.Repeat("中", 1000) // 3000 字节，覆盖所有 1024 内偏移
	for _, pos := range []int{1, 2, 3, 254, 255, 256, 257, 258, 511, 512, 513, 1023, 1024} {
		oldS := unit[:pos] + "世" + unit[:300]
		newS := unit[:pos] + "中" + unit[:300]
		computeDiffOracle(t, oldS, newS, ComputeDiff)
		b1 := []byte(unit + unit)
		if pos < len(b1) {
			b2 := append([]byte(nil), b1...)
			b2[pos] ^= 0x40 // 字节级篡改（含制造非合法 UTF-8 序列）
			computeDiffOracle(t, string(b1), string(b2), ComputeDiff)
		}
	}

	rng := rand.New(rand.NewSource(20261230))
	atoms := []string{"a", "b", "中", "世", "喵", "咪", "猫", "🐱", "🚀", "，", "。", "\n", " ", "0"}
	randStr := func(maxAtoms int) string {
		k := rng.Intn(maxAtoms + 1)
		var sb strings.Builder
		for i := 0; i < k; i++ {
			sb.WriteString(atoms[rng.Intn(len(atoms))])
		}
		return sb.String()
	}
	for i := 0; i < 20000; i++ {
		var a, b string
		switch i % 4 {
		case 0:
			a, b = randStr(80), randStr(80)
		case 1:
			pre := randStr(120)
			a, b = pre+randStr(6), pre+randStr(6)
		case 2:
			pre, suf := randStr(60), randStr(40)
			a, b = pre+suf, pre+randStr(4)+suf
		default:
			pre := strings.Repeat("喵递邮局送信测试", 300)
			a, b = pre+randStr(4), pre+randStr(4)
		}
		computeDiffOracle(t, a, b, ComputeDiff)
	}
}

// 变异体自检：证明 oracle 能抓出“去掉 UTF-8 边界回退”和“块步长跨跳未比区间”两类错误。
func TestComputeDiffOracleCatchesMutants(t *testing.T) {
	mutantNoRuneBacktrack := func(oldTxt, newTxt string) (int, string) {
		limit := len(oldTxt)
		if len(newTxt) < limit {
			limit = len(newTxt)
		}
		common := 0
		for common < limit && oldTxt[common] == newTxt[common] {
			common++
		}
		return utf8.RuneCountInString(oldTxt[common:]), newTxt[common:]
	}
	mutantSkipBlock := func(oldTxt, newTxt string) (int, string) {
		limit := len(oldTxt)
		if len(newTxt) < limit {
			limit = len(newTxt)
		}
		common := 0
		const block = 256
		for common+block <= limit {
			if oldTxt[common:common+block] != newTxt[common:common+block] {
				break
			}
			common += block + 64 // 错误：跳过 64 字节未比较
		}
		for common < limit && oldTxt[common] == newTxt[common] {
			common++
		}
		if common < limit {
			for common > 0 && !utf8.RuneStart(oldTxt[common]) {
				common--
			}
		}
		return utf8.RuneCountInString(oldTxt[common:]), newTxt[common:]
	}

	mustFail := func(name string, fn func(string, string) (int, string), a, b string) {
		t.Helper()
		wDel, wAdd := referenceComputeDiff(a, b)
		gDel, gAdd := fn(a, b)
		if gDel == wDel && gAdd == wAdd {
			t.Fatalf("变异体 %s 未被判别用例抓出，oracle 不敏感！", name)
		}
	}
	mustFail("去掉RuneStart回退", mutantNoRuneBacktrack, "中", "世")
	pre := strings.Repeat("a", 256) + "X" + strings.Repeat("b", 300)
	mustFail("块步长跨跳漏掉中段差异", mutantSkipBlock, pre, strings.Replace(pre, "X", "Y", 1))
}
