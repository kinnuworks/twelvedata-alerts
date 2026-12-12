// Package rule owns a trader's rule: it parses and validates the condition (all, any and
// left-op-right comparisons over registered operands and operators), decides whether the rule
// runs on the stream, on daily candles or on news, and evaluates it so it fires once each time
// its condition becomes true. It also stores rules and serves the rules API.
package rule
