package tradesmarttest

import (
	"encoding/json"
	"maps"
	"strconv"
	"strings"
	"time"
)

// The stream protocol (documented): a -> ak, t / d -> one tk / dk per key with the current quote,
// u -> uk (same k), ud -> udk, o -> nothing (order updates have no acknowledgement), uo -> uok, p -> pk,
// up -> upk, h -> hk unless silenced. And the state events: om after every order change, pm after a fill,
// tf and df after a Tick.

// depthPrices and depthQuantities are the five-level depth keys of a dk.
var (
	depthPrices     = levels("bp", "sp")
	depthQuantities = levels("bq", "sq", "bo", "so")
)

// reply answers one client message.
func (srv *streamServer) reply(c *streamConn, message map[string]any) {
	now := time.Now()
	switch text(message["t"]) {
	case "a":
		refused := srv.refuseLogin.CompareAndSwap(true, false)
		c.send(connectAck(text(message["uid"]), !refused))
	case "h":
		if !srv.silenced.Load() {
			c.send(map[string]any{"t": "hk", "ft": epochText(now)})
		}
	case "t", "d":
		srv.subscribe(c, text(message["t"]), streamKeys(message), now)
	case "u":
		c.mu.Lock()
		for _, k := range streamKeys(message) {
			delete(c.touchline, k)
		}
		c.mu.Unlock()
		c.send(map[string]any{"t": "uk", "k": text(message["k"])})
	case "ud":
		c.mu.Lock()
		for _, k := range streamKeys(message) {
			delete(c.depth, k)
		}
		c.mu.Unlock()
		c.send(map[string]any{"t": "udk"})
	case "o":
		c.mu.Lock()
		c.orders = true // documented: no acknowledgement
		c.mu.Unlock()
	case "uo":
		c.mu.Lock()
		c.orders = false
		c.mu.Unlock()
		c.send(map[string]any{"t": "uok"})
	case "p":
		c.mu.Lock()
		c.positions = true
		c.mu.Unlock()
		c.send(map[string]any{"t": "pk", "uid": text(message["uid"])})
	case "up":
		c.mu.Lock()
		c.positions = false
		c.mu.Unlock()
		c.send(map[string]any{"t": "upk"})
	}
}

// subscribe adds the keys of a t or d message and queues one tk or dk per key with the current quote. The
// state lock is held throughout, so a Tick made meanwhile is queued after the acknowledgement, never before.
func (srv *streamServer) subscribe(c *streamConn, kind string, keys []string, now time.Time) {
	ack := "tk"
	if kind == "d" {
		ack = "dk"
	}
	srv.s.mu.Lock()
	defer srv.s.mu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, k := range keys {
		if kind == "t" {
			c.touchline[k] = true
		} else {
			c.depth[k] = true
		}
		exchange, token, _ := strings.Cut(k, "|")
		key := instrumentKey{exchange, token}
		message := quoteSnapshot(ack, exchange, token, srv.s.instruments[key], srv.s.quotes[key], now)
		if data, err := json.Marshal(message); err == nil {
			c.sendLocked(data)
		}
	}
}

// streamKeys are the instrument keys of a message's k ("NSE|22#NSE|23").
func streamKeys(message map[string]any) []string {
	var out []string
	for _, k := range strings.Split(text(message["k"]), "#") {
		if k != "" {
			out = append(out, k)
		}
	}
	return out
}

// ---- messages ----

// connectAck is the connect acknowledgement (s="OK" as observed live, "Not_Ok" when refused).
func connectAck(uid string, ok bool) map[string]any {
	status := "Not_Ok"
	if ok {
		status = "OK"
	}
	return map[string]any{"t": "ak", "uid": uid, "s": status}
}

// quoteSnapshot is a tk or dk: the instrument's current quote, zero where nothing was set.
func quoteSnapshot(kind, exchange, token string, instrument, fields map[string]any, now time.Time) map[string]any {
	b := base(instrument)
	message := map[string]any{
		"t": kind, "e": exchange, "tk": token, "ts": text(instrument["tsym"]), "pp": b["pp"], "ti": b["ti"],
		"ls": b["ls"], "pc": "0.00", "poi": "0", "toi": "0", "ft": epochText(now),
	}
	for _, key := range []string{"lp", "o", "h", "l", "c", "ap", "bp1", "sp1"} {
		message[key] = "0.00"
	}
	for _, key := range []string{"v", "oi", "bq1", "sq1"} {
		message[key] = "0"
	}
	if kind == "dk" {
		for _, key := range depthPrices {
			if _, set := message[key]; !set {
				message[key] = "0.00"
			}
		}
		for _, key := range depthQuantities {
			if _, set := message[key]; !set {
				message[key] = "0"
			}
		}
		for _, key := range []string{"cp", "lc", "uc", "ue", "le", "52h", "52l"} {
			message[key] = "0.00"
		}
		message["ltt"], message["ltq"], message["tbq"], message["tsq"] = "", "0", "0", "0"
	}
	for key, value := range fields {
		if key != "tsym" && key != "token" {
			message[key] = value
		}
	}
	message["t"] = kind
	return message
}

// quoteFeed is a tf or df: only the changed fields besides t, e, tk and ft.
func quoteFeed(kind, exchange, token string, fields map[string]any, now time.Time) map[string]any {
	message := maps.Clone(fields)
	message["t"], message["e"], message["tk"], message["ft"] = kind, exchange, token, epochText(now)
	return message
}

// orderUpdate is the om of a change of the order; f is the fill, nil when the change is not a fill.
func orderUpdate(o *OfflineOrder, clientID string, now time.Time, report string, f *fill) map[string]any {
	fillTimeText, fillID, fillQuantity, fillPrice := "", "", "", ""
	if f != nil {
		fillTimeText, fillID = fillTime(now), f.id
		fillQuantity, fillPrice = strconv.FormatInt(f.quantity, 10), money(f.price)
	}
	exchangeID := ""
	if o.Status != "PENDING" && o.Status != "REJECTED" {
		exchangeID = exchangeOrderID(o)
	}
	cancelled := "0"
	if o.Status == "CANCELED" {
		cancelled = strconv.FormatInt(o.Quantity-o.FilledQuantity, 10)
	}
	return map[string]any{
		"t": "om", "norenordno": o.ID, "uid": clientID, "actid": clientID, "exch": o.Exchange, "tsym": o.Symbol,
		"qty": strconv.FormatInt(o.Quantity, 10), "prc": priceText(o.Price, "0.00"), "pcode": o.Product,
		"status": o.Status, "reporttype": report, "trantype": o.Side, "prctyp": o.OrderType,
		"ret": payloadText(o, "ret", "DAY"), "fillshares": strconv.FormatInt(o.FilledQuantity, 10),
		"avgprc": averageText(o.AveragePrice, ""), "fltm": fillTimeText, "flid": fillID, "flqty": fillQuantity,
		"flprc": fillPrice, "rejreason": o.RejectReason, "exchordid": exchangeID, "cancelqty": cancelled,
		"remarks": payloadText(o, "remarks", ""), "dscqty": payloadText(o, "dscqty", "0"),
		"trgprc": priceText(o.TriggerPrice, "0.00"), "exch_tm": fillTime(now), "amo": "No", "tm": epochText(now),
		"ntm": strconv.FormatInt(now.UnixMicro()*1000, 10),
	}
}

// positionUpdateKeys are the PositionBook keys a pm repeats.
var positionUpdateKeys = []string{"exch", "token", "tsym", "uid", "actid", "prd", "daybuyqty", "daysellqty",
	"daybuyamt", "daysellamt", "cfbuyqty", "cfsellqty", "cfbuyamt", "cfsellamt", "openbuyqty", "opensellqty",
	"openbuyamt", "opensellamt", "rpnl", "netqty", "totbuyamt", "totsellamt", "totbuyavgprc", "totsellavgprc"}

// positionUpdate is the pm of a position record.
func positionUpdate(row map[string]any) map[string]any {
	message := map[string]any{"t": "pm"}
	for _, key := range positionUpdateKeys {
		if v, ok := row[key]; ok {
			message[key] = v
		} else {
			message[key] = ""
		}
	}
	orZero := func(key string) any {
		if v, ok := row[key]; ok {
			return v
		}
		return "0.00"
	}
	message["buyavgprc"], message["sellavgprc"] = orZero("totbuyavgprc"), orZero("totsellavgprc")
	message["child_orders"] = []any{map[string]any{"exch": text(row["exch"]), "tsym": text(row["tsym"]),
		"netqty": row["netqty"]}}
	return message
}
