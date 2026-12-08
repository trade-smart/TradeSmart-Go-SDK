// Package analytics holds the option-chain analytics of the TradeSmart SDK: the put-call ratio (PCR),
// max pain (MaxPainOf) and the open-interest buildup classification (ClassifyBuildup,
// ClassifyBuildupFloat, BuildupFromSnapshot), and the records they work on and return:
// OptionChainSnapshot and its ChainRow values, MaxPain, BuildupReading and the Buildup states. Prices,
// open interest and volumes are decimal.Decimal values. The package imports nothing from the SDK's root package.
package analytics
