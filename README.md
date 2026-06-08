# masobot

A starter Kalshi trading bot running the two production patterns (`pattern_l` and `pattern_lc`) from the autobet-v3 family. These patterns have a ~99% win rate over thousands of fires on Kalshi 15-minute crypto markets.

**This is a real-money trading bot. Start small.** Default settings are deliberately conservative:
- 1 contract per fire
- $2 daily loss budget per engine ($4 total)
- 1 loss on any coin = that coin shuts off for the day

Once you've watched it run for a few days and trust it, you can scale up.

---

## How the bot works (quick mental model)

The bot watches Kalshi 15-minute crypto-price markets (BTC, ETH, SOL, XRP, DOGE, HYPE, BNB). Each market settles every 15 minutes — "will COIN be above $TARGET at 1:15am ET?" YES contracts pay $1 if it is, $0 otherwise. Bot strategies look for moments when the market has locked in (yes_bid ≥ $0.95 means "almost certain YES wins") and buy the locked-in side near settlement for a tiny but reliable profit.

- `pattern_l` — taker on the locked side, sl 5-100 seconds before settle
- `pattern_lc` — maker_rest at $0.99 on the locked side, sl 5-105 seconds before settle

Both fire 99¢ entries on the favored side. Each trade wins ~$0.01-0.05 net of fees. Volume × consistency is what makes the strategy profitable.

---

## Setup

### 1. Spin up an EC2 instance

- AMI: Ubuntu 22.04 LTS (or 24.04)
- Instance type: `t3.small` (2 vCPU, 2GB RAM) is plenty. `t3.micro` works for a few coins but may get tight.
- Storage: 20GB gp3
- Security group: allow inbound SSH (22) from your IP. **Optionally** allow port 7781 from your IP only if you want to view the dashboard.

SSH in:
```bash
ssh -i your-key.pem ubuntu@<ec2-public-ip>
```

### 2. Install Go

```bash
wget https://go.dev/dl/go1.22.5.linux-amd64.tar.gz
sudo tar -C /usr/local -xzf go1.22.5.linux-amd64.tar.gz
echo 'export PATH=$PATH:/usr/local/go/bin' >> ~/.bashrc
source ~/.bashrc
go version  # should print go1.22.5
```

### 3. Clone the bot

```bash
git clone https://github.com/crustaison/masobot.git ~/masobot
cd ~/masobot
```

### 4. Set up your Kalshi API key

You need a Kalshi account with the [API access enabled](https://kalshi.com/about/keys). After generating an API key pair on Kalshi:

```bash
# Save your private key to ~/kalshi.key
nano ~/kalshi.key
# (paste the private key contents — should start with "-----BEGIN" )
chmod 600 ~/kalshi.key
```

Then put your API access key ID in an environment variable:
```bash
echo 'export KALSHI_KEY_ID="your-key-id-here"' >> ~/.bashrc
echo 'export KALSHI_KEY_PATH="/home/ubuntu/kalshi.key"' >> ~/.bashrc
source ~/.bashrc
```

### 5. Build and run

```bash
cd ~/masobot
mkdir -p data
go build -o bin/masobot ./cmd/autobet-v3
./bin/masobot -db data/masobot.db -http :7781
```

You should see log output streaming. Press Ctrl-C to stop.

### 6. Run as a background service

For long-running operation, use `nohup` or systemd. Simplest:
```bash
KALSHI_KEY_PATH=/home/ubuntu/kalshi.key nohup ./bin/masobot \
  -db /home/ubuntu/masobot/data/masobot.db -http :7781 \
  >> /home/ubuntu/masobot/masobot.log 2>&1 &
```

To stop:
```bash
pkill -x masobot
```

### 7. Check the dashboard (optional)

If you opened port 7781 in your security group, visit `http://<ec2-public-ip>:7781` to see live activity, balance, and recent fills.

---

## Watching the bot work

**Tail the log:**
```bash
tail -f masobot.log
```

**Check balance and PnL:**
```bash
curl -s http://localhost:7781/balance | python3 -m json.tool
sqlite3 data/masobot.db "SELECT strategy, COUNT(*) n, SUM(CASE WHEN result='WIN' THEN 1 ELSE 0 END) w, ROUND(SUM(pnl_usd),2) pnl FROM orders WHERE result IN ('WIN','LOSS') AND live_order_id IS NOT NULL GROUP BY strategy;"
```

---

## Tuning (after you trust the bot)

All sizing config is in `internal/strategies/pattern_l.go` and `pattern_lc.go`:
- `contractsRest`: default contracts per fire
- `liveYesMaker` / `liveNoBuyer` maps: per-coin contract overrides
- `budgetUSD`: global daily loss cap for that engine
- `liveCoinBudget`: per-coin daily loss cap
- `liveCoinLossKill`: how many losses on a coin before disabling it for the day

Rebuild after editing:
```bash
go build -o bin/masobot ./cmd/autobet-v3
pkill -x masobot
# restart with the command from step 6
```

---

## Where to look in the code

| File | What it does |
|---|---|
| `cmd/autobet-v3/main.go` | Entry point — initializes db, kalshi client, strategies, execution |
| `internal/strategies/pattern_l.go` | The L strategy (taker) |
| `internal/strategies/pattern_lc.go` | The LC strategy (maker_rest at $0.99) |
| `internal/strategies/engine.go` | Strategy registration + tick loop |
| `internal/adapter/ws_stream.go` | Kalshi WebSocket ingestion |
| `internal/adapter/kalshi.go` | Kalshi REST client |
| `internal/execution/service.go` | Routes intents to paper or live execution |
| `internal/db/schema.sql` | SQLite schema |
| `internal/dashboard/` | HTTP dashboard |

---

## When things break

If you get a "Claude" running in your terminal next to the bot, ask it specific questions like:
- "Why did pattern_l.no_buyer skip this fire?" (then paste the log line)
- "Show me the WR for SOL last 24 hours"
- "What's the current Kalshi balance and how do I see it?"
- "I want to add HYPE back to the bot — what files do I edit?"

The bot is meant to be readable. Claude can walk you through any part.

---

## Safety notes

- **Never check your Kalshi private key into git.** The `.gitignore` already excludes `kalshi.key`.
- The default $2 daily budgets are loss caps — once an engine loses $2 net, it stops firing live for the day. Reset by editing `budgetResetTs` in the code to a fresh unix timestamp.
- Real money is being traded. Start with a small Kalshi deposit ($25-50) until you're confident.
- Markets pause from 3:00–5:00 AM ET daily for maintenance. The bot detects this and quiets down automatically.
