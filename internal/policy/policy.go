// Package policy implements the annotation contract inspired by topolvm/pvc-autoresizer.
// See NOTICE for upstream attribution. Capacity arithmetic and safety checks are new.
package policy

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
)

const Prefix = "resize.sealos.io/"
const Gi int64 = 1 << 30

type Amount struct {
	Percent int64
	Bytes   int64
}
type Policy struct {
	Limit     int64
	Threshold Amount
	Inodes    int64
	Increase  Amount
	Cooldown  time.Duration
}

// Bytes rejects fractional bytes, nonpositive values and quantities outside int64.
func Bytes(s string) (int64, error) {
	q, e := resource.ParseQuantity(s)
	if e != nil {
		return 0, fmt.Errorf("invalid storage quantity")
	}
	v, ok := new(big.Int).SetString(q.AsDec().UnscaledBig().String(), 10)
	if !ok {
		return 0, fmt.Errorf("invalid storage quantity")
	}
	scale := q.AsDec().Scale()
	if scale < -20 || scale > 20 {
		return 0, fmt.Errorf("storage quantity exponent out of range")
	}
	if scale > 0 {
		d := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(scale)), nil)
		rem := new(big.Int)
		v.QuoRem(v, d, rem)
		if rem.Sign() != 0 {
			return 0, fmt.Errorf("fractional storage byte")
		}
	} else if scale < 0 {
		v.Mul(v, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-scale)), nil))
	}
	if !v.IsInt64() || v.Sign() <= 0 {
		return 0, fmt.Errorf("storage quantity must be a positive int64")
	}
	return v.Int64(), nil
}
func amount(s string, zero bool, quantity bool) (Amount, error) {
	if strings.HasSuffix(s, "%") {
		n, e := strconv.ParseInt(strings.TrimSuffix(s, "%"), 10, 64)
		if e != nil || n < 0 || n > 100 || (!zero && n == 0) {
			return Amount{}, fmt.Errorf("percentage out of range")
		}
		return Amount{Percent: n}, nil
	}
	if !quantity {
		return Amount{}, fmt.Errorf("percentage required")
	}
	n, e := Bytes(s)
	return Amount{Bytes: n}, e
}
func Parse(a map[string]string, maxBytes int64) (Policy, error) {
	get := func(k, d string) string {
		if s, ok := a[Prefix+k]; ok {
			return s
		}
		return d
	}
	var p Policy
	var e error
	if p.Limit, e = Bytes(get("storage_limit", "")); e != nil {
		return p, fmt.Errorf("storage_limit: %w", e)
	}
	if maxBytes > 0 && p.Limit > maxBytes {
		return p, fmt.Errorf("storage_limit exceeds platform limit")
	}
	if p.Threshold, e = amount(get("threshold", "10%"), true, true); e != nil {
		return p, fmt.Errorf("threshold: %w", e)
	}
	inode, e := amount(get("inodes-threshold", "10%"), true, false)
	if e != nil {
		return p, fmt.Errorf("inodes-threshold: %w", e)
	}
	p.Inodes = inode.Percent
	if p.Threshold.Percent == 0 && p.Threshold.Bytes == 0 && p.Inodes == 0 {
		return p, fmt.Errorf("at least one trigger must be enabled")
	}
	if p.Increase, e = amount(get("increase", "10%"), false, true); e != nil {
		return p, fmt.Errorf("increase: %w", e)
	}
	if p.Cooldown, e = time.ParseDuration(get("cooldown", "5m")); e != nil || p.Cooldown <= 0 {
		return p, fmt.Errorf("cooldown must be positive")
	}
	return p, nil
}
func lessRatio(a, b, p int64) bool {
	left := new(big.Int).Mul(big.NewInt(a), big.NewInt(100))
	right := new(big.Int).Mul(big.NewInt(b), big.NewInt(p))
	return left.Cmp(right) < 0
}
func (p Policy) Triggered(capacity, available, inodes, free int64) bool {
	return p.Threshold.Bytes > 0 && available < p.Threshold.Bytes || p.Threshold.Percent > 0 && lessRatio(available, capacity, p.Threshold.Percent) || p.Inodes > 0 && lessRatio(free, inodes, p.Inodes)
}
func (p Policy) Target(request, capacity int64) (int64, error) {
	base := max(request, capacity)
	if base <= 0 {
		return 0, fmt.Errorf("invalid current capacity")
	}
	if base >= p.Limit {
		return base, nil
	}
	increment := big.NewInt(p.Increase.Bytes)
	if p.Increase.Percent > 0 {
		increment.Mul(big.NewInt(base), big.NewInt(p.Increase.Percent))
		increment.Add(increment, big.NewInt(99))
		increment.Quo(increment, big.NewInt(100))
	}
	target := new(big.Int).Add(big.NewInt(base), increment)
	target.Add(target, big.NewInt(Gi-1))
	target.Quo(target, big.NewInt(Gi))
	target.Mul(target, big.NewInt(Gi))
	if target.Cmp(big.NewInt(p.Limit)) > 0 {
		return p.Limit, nil
	}
	if !target.IsInt64() || target.Int64() > math.MaxInt64 {
		return 0, fmt.Errorf("target overflow")
	}
	return target.Int64(), nil
}
