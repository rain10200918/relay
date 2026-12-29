package main

import (
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"slices"
)

type latency struct {
	P50 int `json:"p50"`
	P95 int `json:"p95"`
}

func distribution(a []int) latency {
	slices.Sort(a)
	must(len(a) > 0 && a[0] >= 0, "invalid observed latency")
	return latency{quantile(a, 50), quantile(a, 95)}
}

type result struct {
	Mode                    string   `json:"mode"`
	VirtualSeconds          int      `json:"virtual_seconds"`
	Submits                 int      `json:"upstream_submits"`
	Success                 int      `json:"delivered"`
	Failed                  int      `json:"failed"`
	Throughput              float64  `json:"delivered_per_minute"`
	Polls                   int      `json:"polls"`
	PollMean                float64  `json:"polls_per_task"`
	Queue                   latency  `json:"queue_seconds"`
	QueueMax                int      `json:"max_queue_seconds_all"`
	QueueDeadline           int      `json:"queue_at_least_900s_all"`
	Detection               latency  `json:"detection_seconds"`
	Total                   latency  `json:"delivery_seconds"`
	PeakActive              int      `json:"peak_active_per_account"`
	PeakKeyActive           int      `json:"peak_active_per_key"`
	PeakAccountMinute       int      `json:"peak_account_60s"`
	PeakKeyMinute           int      `json:"peak_key_60s"`
	PeakKeySecond           int      `json:"peak_key_1s"`
	Throttled               int      `json:"http_429"`
	OutagePolls             int      `json:"outage_poll_errors"`
	SubmitWhilePollBlocked  int      `json:"submitted_under_poll_pressure"`
	DuplicateCreates        int      `json:"duplicate_creates_ignored"`
	DuplicateReceipts       int      `json:"duplicate_receipts_ignored"`
	PerSecond               int      `json:"billed_per_second"`
	Flat                    int      `json:"billed_per_job"`
	Sales                   int      `json:"customer_paid_milli_cny"`
	Cost                    int      `json:"procurement_milli_cny"`
	Reconciled              bool     `json:"reconciled"`
	Wallets                 []wallet `json:"wallets_milli_cny"`
	queue, detection, total []int
}

type comparison struct {
	Accounts int      `json:"accounts"`
	Keys     int      `json:"keys"`
	Tasks    int      `json:"tasks"`
	Depth    int      `json:"depth_per_tenant_per_account"`
	Digest   string   `json:"fixture_sha256"`
	Runs     []result `json:"runs"`
}

func compare(scopes, count, depth int) comparison {
	fixtures := make([][]request, scopes)
	for i := range scopes {
		fixtures[i] = workload(i, count)
	}
	raw, err := json.Marshal(fixtures)
	if err != nil {
		panic(err)
	}
	c := comparison{Accounts: scopes, Keys: 2 * scopes, Tasks: count * scopes, Depth: depth, Digest: fmt.Sprintf("%x", sha256.Sum256(raw))}
	for _, mode := range []string{legacy, fixed, adaptive} {
		out := result{Mode: mode}
		b := newBooks(scopes)
		stations := make([]station, scopes)
		for i, r := range fixtures {
			stations[i] = station{scope: i, mode: mode, requests: r, book: b, stats: &out}
			stations[i].start(depth)
		}
		for now := 0; out.Success+out.Failed < c.Tasks; now++ {
			must(now < 1000000, "simulation stalled")
			for i := range stations {
				s := &stations[i]
				if len(s.active)+len(s.queue) > 0 {
					s.tick(now)
				}
			}
		}
		for i := range stations {
			stations[i].audit()
		}
		b.reconcile(&out)
		must(out.Submits == c.Tasks && out.Success+out.Failed == c.Tasks && out.PerSecond+out.Flat == out.Success, "incomplete accounting")
		must(out.DuplicateCreates == c.Tasks && out.DuplicateReceipts == c.Tasks, "duplicate mismatch")
		if len(c.Runs) > 0 {
			first := c.Runs[0]
			must(out.Success == first.Success && out.Cost == first.Cost && out.Sales == first.Sales, "policy changed financial totals")
		}
		out.Throughput = math.Round(float64(out.Success)*6000/float64(out.VirtualSeconds)) / 100
		out.PollMean = math.Round(float64(out.Polls)*100/float64(c.Tasks)) / 100
		out.Queue = distribution(out.queue)
		out.Detection = distribution(out.detection)
		out.Total = distribution(out.total)
		c.Runs = append(c.Runs, out)
	}
	return c
}

func main() {
	depth := flag.Int("depth", 3, "outstanding orders including queue per tenant and account")
	flag.Parse()
	must(*depth >= 1 && *depth <= 75, "depth must be 1..75")
	report := struct {
		Assumptions []string     `json:"assumptions"`
		Cases       []comparison `json:"cases"`
	}{[]string{
		"进程内 1 秒步长虚拟时钟，复用 Inflight 和 Forecast.Next。未接入 Redis、数据库、HTTP、对象存储及真实计费。发现成功即交付。",
		fmt.Sprintf("固定种子 20261223，每账号 600 任务。8 租户每站各 %d 个含排队在途，原租户结单补下一笔，全部排空。站点绑定固定，新单 FIFO，不跨站重试。排队达到 900 秒单独计数，不主动截断样本。", *depth),
		"生成耗时约 60% 为 30～120 秒，其余 121～600 秒。按账号和模型，仅用最近 24 小时至多 128 条已发现的成功回执。申请时长 5 或 16 秒。",
		"同一输入依次运行旧 8 并发查单受限时停派（首查 1 秒后续 5 秒），动态容量固定 12 秒查单，动态容量分位数查单。后两组单 Key 和账号保护上限均为 96。",
		"账号 120/60s，Key 60/60s、10/1s，单任务间隔 5s。每站 30 秒停机，指定任务首查 429 冷却 15 秒，冷却期内暂停派发与查单。每单重复创建和终态重放各一次。",
		"客户每申请秒 0.5 元。4 站分别按 3.5/55、3.2/62、4.1/50、3.8/57 豆每秒/每条取低，100 豆=1 元。奇数站共享、偶数站独立采购钱包。金额用千分之一元。",
		"吞吐以成功笔数除以含排空最慢账号耗时。延时只统计成功，分别为提交到派发、真实生成完成到查到结果、提交到发现成功。平均查单含失败、429、停机出站请求。",
	}, []comparison{compare(1, 600, *depth), compare(4, 600, *depth)}}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		panic(err)
	}
}
