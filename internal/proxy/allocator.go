package proxy

import (
	"cmp"
	"fmt"
	"slices"
	"strings"

	"fymuse/internal/store"
)

const (
	StrategySmart       = "智能分配（独享静态优先）"
	StrategyStaticOnly  = "仅静态 IP（一对一独享优先）"
	StrategyDynamicOnly = "仅动态 IP（独立粘性会话）"
)

// NormalizeStrategy 兼容旧版数据库长文案并统一映射为无截断标准策略名
func NormalizeStrategy(raw string) string {
	s := strings.TrimSpace(raw)
	switch {
	case s == StrategyStaticOnly || strings.HasPrefix(s, "仅分配静态") || strings.HasPrefix(s, "仅静态"):
		return StrategyStaticOnly
	case s == StrategyDynamicOnly || strings.HasPrefix(s, "仅分配动态") || strings.HasPrefix(s, "仅动态"):
		return StrategyDynamicOnly
	default:
		return StrategySmart
	}
}

// AutoAssignProxies 将代理池中的静态 IP 或动态 IP 智能分配到目标账号环境列表中
func AutoAssignProxies(st *store.Store, targetAccountIDs []int64, strategy string) (assigned int, err error) {
	strategy = NormalizeStrategy(strategy)
	if len(targetAccountIDs) == 0 {
		return 0, nil
	}
	allProxies, err := st.ListProxies(store.ProxyFilter{Limit: 10000})
	if err != nil {
		return 0, fmt.Errorf("读取代理池失败: %w", err)
	}
	if len(allProxies) == 0 {
		return 0, fmt.Errorf("代理池为空，请先在「代理池」中导入静态或动态 IP")
	}

	var statics, dynamics []store.ProxyItem
	for _, p := range allProxies {
		if p.Status == "fail" {
			continue
		}
		if p.Kind == store.ProxyKindDynamic {
			dynamics = append(dynamics, p)
		} else {
			statics = append(statics, p)
		}
	}
	// 若全部未测或测速均未通过，兜底允许使用非 ok 节点以便用户先行绑定
	if len(statics) == 0 && len(dynamics) == 0 {
		for _, p := range allProxies {
			if p.Kind == store.ProxyKindDynamic {
				dynamics = append(dynamics, p)
			} else {
				statics = append(statics, p)
			}
		}
	}

	switch strategy {
	case StrategyStaticOnly:
		if len(statics) == 0 {
			return 0, fmt.Errorf("代理池中暂无可用的静态 IP 节点")
		}
	case StrategyDynamicOnly:
		if len(dynamics) == 0 {
			return 0, fmt.Errorf("代理池中暂无可用的动态 IP 节点")
		}
	}

	// 动态维护内存中的占用计数以便同一批次均匀分配
	usage := make(map[int64]int, len(allProxies))
	for _, p := range allProxies {
		usage[p.ID] = p.AssignedCount
	}
	// 扣除即将重新分配的目标账号自身原有的占用，避免重复计算
	allAccs, _ := st.ListAccounts(store.AccountFilter{Limit: 10000})
	targetSet := make(map[int64]bool, len(targetAccountIDs))
	for _, id := range targetAccountIDs {
		targetSet[id] = true
	}
	for _, a := range allAccs {
		if targetSet[a.ID] && a.ProxyID > 0 {
			if usage[a.ProxyID] > 0 {
				usage[a.ProxyID]--
			}
		}
	}

	pickLeastStatic := func(requireFree bool) *store.ProxyItem {
		if len(statics) == 0 {
			return nil
		}
		slices.SortStableFunc(statics, func(a, b store.ProxyItem) int {
			if c := cmp.Compare(usage[a.ID], usage[b.ID]); c != 0 {
				return c
			}
			// 优先已测速通过且延迟低的节点
			aOk, bOk := a.Status == "ok", b.Status == "ok"
			if aOk != bOk {
				if aOk {
					return -1
				}
				return 1
			}
			if a.LatencyMs > 0 && b.LatencyMs > 0 {
				if c := cmp.Compare(a.LatencyMs, b.LatencyMs); c != 0 {
					return c
				}
			}
			return cmp.Compare(a.ID, b.ID)
		})
		best := &statics[0]
		if requireFree && usage[best.ID] > 0 {
			return nil
		}
		return best
	}

	pickLeastDynamic := func() *store.ProxyItem {
		if len(dynamics) == 0 {
			return nil
		}
		slices.SortStableFunc(dynamics, func(a, b store.ProxyItem) int {
			if c := cmp.Compare(usage[a.ID], usage[b.ID]); c != 0 {
				return c
			}
			return cmp.Compare(a.ID, b.ID)
		})
		return &dynamics[0]
	}

	for _, accID := range targetAccountIDs {
		var chosen *store.ProxyItem
		switch strategy {
		case StrategyStaticOnly:
			chosen = pickLeastStatic(false)
		case StrategyDynamicOnly:
			chosen = pickLeastDynamic()
		default:
			// 智能优先：1. 空闲独享静态 IP -> 2. 动态粘性 IP -> 3. 最少复用的静态 IP
			chosen = pickLeastStatic(true)
			if chosen == nil {
				chosen = pickLeastDynamic()
			}
			if chosen == nil {
				chosen = pickLeastStatic(false)
			}
		}
		if chosen == nil {
			continue
		}
		mode := store.ProxyModeStatic
		if chosen.Kind == store.ProxyKindDynamic {
			mode = store.ProxyModeDynamic
		}
		if err := st.BindAccountProxy(accID, chosen.ID, mode); err != nil {
			return assigned, err
		}
		// 若分配的是已在代理池测速通过的静态独享 IP，直接复用已知出口 IP、城市、时区与经纬度信息，0ms 完成指纹定位无需重复跨洋测速
		if chosen.Kind == store.ProxyKindStatic && chosen.ExitIP != "" {
			_ = st.UpdateAccountProbeGeo(accID, chosen.ExitIP, chosen.Region, chosen.City, chosen.Timezone, chosen.Latitude, chosen.Longitude, chosen.LatencyMs)
		}
		usage[chosen.ID]++
		assigned++
	}
	return assigned, nil
}
