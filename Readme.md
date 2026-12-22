> **Licensing update (31 October 2026):** The current policy requires prior written permission for reuse and a separate agreement for AI training. See [LICENSE](LICENSE). Earlier grants remain valid for previously licensed material; [LICENSE.previous](LICENSE.previous) preserves those terms. Any older license descriptions below describe the previous policy. Contact [ei@nsisong.com](mailto:ei@nsisong.com).

# Trade Algo Go

Test trading strategies on past crypto prices, then paper trade them on live ones. Prices are real and come from Coinbase's public feed. The money is pretend: no account is needed, and there is no code that can place a real order.

## Run it

You need Go 1.26 or newer.

```bash
git clone https://github.com/1cbyc/go-tradealgo.git
cd go-tradealgo

go run . backtest
```

| Command | What it does |
|---|---|
| `backtest` | tests a strategy on a year of hourly BTC-USD prices |
| `paper` | trades live prices until you press ctrl+c |
| `status` | shows how the paper run is doing |
| `simulate` | uses made-up prices, without a network |

Add `-h` after a command to see every flag. Some examples:

```bash
go run . backtest -product ETH-USD -days 730 -strategy ema -short 24 -long 120
go run . backtest -until 2025-06-30 -trailing-stop 0.05 -v
go run . paper -products BTC-USD,ETH-USD
```

## Strategies

Each one reads hourly closing prices and either holds the coin or holds cash.

| Name | Holds when | Flags |
|---|---|---|
| `sma` | the short average is above the long average | `-short`, `-long` |
| `ema` | the same, with averages that favour recent prices | `-short`, `-long` |
| `reversion` | from a sharp dip below the average until the price is back at it | `-long`, `-entry` |

To add one, implement `Strategy` in `internal/strategies` and add it to `New`.

## What it assumes

- A strategy's order fills at the next price, never the price that produced the signal. In a backtest, a stop or profit target fills at its own level, or at the bar's opening price if that is already past it.
- Every fill pays a 0.1% fee and 0.05% slippage. Real costs depend on the exchange and account.
- It starts with $10,000 and puts at most $5,000 into one position.
- Buy and hold is measured with the same size limit and costs.
- When one bar touches both a stop and a profit target, the backtest assumes the stop came first.

## Safety limits

| Flag | Default | Effect |
|---|---|---|
| `-max-drawdown` | 25% | sells everything and stops buying for the rest of the run |
| `-max-entries` | 10 | most buys in one UTC day |
| `-stop-loss` | off | sells this far below the buy price |
| `-take-profit` | off | sells this far above the buy price |
| `-trailing-stop` | off | sells this far below the highest price since the buy |

The daily limit only blocks buys. The other four close positions, and no limit can block a sale. After a stop, the strategy has to give a new signal before it buys again.

## Paper trading

The run is saved to `data/paper.json`, so stopping and starting carries on where it left off. Settings are fixed for a run. To try others, use another `-state` file.

It only trades while it is running. If the computer sleeps or the connection drops, stops are not watched. It catches up afterwards at the price it finds then, as a real bot would. It ignores prices more than two minutes old or from before the latest signal, and waits for a second reading before believing a jump of over 10%.

## How it fits together

| Folder | Job |
|---|---|
| `internal/engine` | the account: fills, costs and limits |
| `internal/strategies` | prices in, wanted position out |
| `internal/coinbase` | downloads prices and keeps them in `data/prices` |
| `internal/backtest` | replays past prices through the engine |
| `internal/paper` | feeds live prices to the same engine |
| `internal/simulator` | made-up prices |
| `internal/report` | measures a run |

A test replays the same prices through both the backtester and the paper trader, with restarts, and requires identical trades.

```bash
go test -race ./...
go run ./tools/hardcoded
```

The second command fails on typed-in results, secrets and personal paths.

## License

Source-available, not open source. See [LICENSE](LICENSE).

This is for research and education. A good backtest does not mean a strategy will make money.
