// Package storetest pins what any store.AnalysisStore and any store.ReadStore
// must do, so that every implementation runs the same suite. It assumes neither
// the first ID nor a clock value: IDs are only compared with each other and
// times with the time around a call. It is imported only from tests.
package storetest
