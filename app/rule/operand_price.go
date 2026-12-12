package rule

import "encoding/json"

// PriceSource serves the price operand: the latest tick on the stream, the close of the latest
// daily candle in daily rules.
type PriceSource interface{ Price() (float64, bool) }

// Price is {"price": {}}.
type Price struct{}

func (Price) Kind() string { return "price" }
func (Price) Key() string  { return "price" }

func (Price) Resolve(env Env) (float64, bool) {
	if s, ok := env.(PriceSource); ok {
		return s.Price()
	}
	return 0, false
}

func init() {
	RegisterOperand("price", func(raw json.RawMessage, path string) (Operand, error) {
		obj, err := object(raw, path)
		if err != nil || len(obj) != 0 {
			return nil, errAt(path, `takes no parameters: write {"price": {}}`)
		}
		return Price{}, nil
	})
}
