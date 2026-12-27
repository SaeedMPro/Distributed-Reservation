package ui

import (
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // Tehran time also works in a minimal container

	"travelsaga/internal/api"
	"travelsaga/internal/catalog"
	"travelsaga/internal/tpm"
)

var digits = strings.NewReplacer("0", "۰", "1", "۱", "2", "۲", "3", "۳", "4", "۴", "5", "۵", "6", "۶", "7", "۷", "8", "۸", "9", "۹")

// fa formats v with Persian digits.
func fa(v any) string { return digits.Replace(fmt.Sprint(v)) }

func faDate(iso string) string {
	d, err := time.Parse(api.DateLayout, iso)
	if err != nil {
		return iso
	}
	return fa(d.Format("02/01/2006"))
}

var tehran = func() *time.Location {
	l, err := time.LoadLocation("Asia/Tehran")
	if err != nil {
		return time.UTC
	}
	return l
}()

func faTime(t time.Time) string { return fa(t.In(tehran).Format("02/01/2006 15:04:05")) }

func faMS(ms float64) string {
	if ms < 10 {
		return strings.Replace(fa(fmt.Sprintf("%.1f", ms)), ".", "٫", 1) + " میلی‌ثانیه"
	}
	return fa(fmt.Sprintf("%.0f", ms)) + " میلی‌ثانیه"
}

var serviceNames = map[api.Service]string{
	api.Flight: "بلیط هواپیما", api.Hotel: "اتاق هتل", api.Conference: "بلیط کنفرانس",
}

var stateNames = map[api.TxState]string{
	api.TxCreated: "ایجاد شد", api.TxHolding: "در حال رزرو موقت", api.TxConfirming: "در حال تأیید نهایی",
	api.TxConfirmed: "تأیید نهایی شد", api.TxCancelling: "در حال لغو رزروها", api.TxCancelled: "لغو شد",
}

var stepNames = map[api.StepStatus]string{
	api.StepPending: "در انتظار شروع", api.StepHolding: "در حال رزرو موقت", api.StepHeld: "رزرو موقت شد",
	api.StepRejected: "رد شد", api.StepUnreachable: "سرور در دسترس نبود", api.StepUnknown: "نتیجه نامشخص",
	api.StepConfirming: "در حال تأیید", api.StepConfirmed: "تأیید شد",
	api.StepCancelling: "در حال لغو", api.StepCancelled: "لغو شد",
}

var reasonNames = map[string]string{
	api.CodeNoCapacity: "ظرفیت تکمیل است", api.CodeNoSuchItem: "مورد درخواستی وجود ندارد",
	api.CodeInvalid: "اطلاعات واردشده معتبر نیست", api.CodeInjected: "شکست شبیه‌سازی‌شده",
	api.CodeTimeout: "پاسخی در مهلت تعیین‌شده نرسید", api.CodeDisconnected: "ارتباط با سرور قطع شد",
	api.CodeUnreachable: "سرور در دسترس نیست", api.CodeUnavailable: "سرور موقتاً پاسخ‌گو نیست",
	api.CodeClosed: "مهلت رزرو موقت تمام شده یا رزرو لغو شده است", api.CodeNotFound: "رزرو پیدا نشد",
	api.CodeRecovered: "ناظر تراکنش هنگام پردازش دوباره راه‌اندازی شد",
	api.CodeMismatch:  "این فرم پیش‌تر با اطلاعات دیگری ارسال شده است", api.CodeInternal: "خطای داخلی",
}

func reason(code string) string {
	if s, ok := reasonNames[code]; ok {
		return s
	}
	return code
}

var eventNames = map[string]string{
	tpm.EvRecovered: "تراکنش پس از راه‌اندازی مجدد ناظر ادامه یافت",
	tpm.EvHoldStart: "ارسال درخواست رزرو موقت (Hold)", tpm.EvHoldRetry: "ارسال دوباره Hold",
	tpm.EvHeld: "رزرو موقت موفق", tpm.EvRejected: "رزرو موقت رد شد",
	tpm.EvUnknown: "مهلت تمام شد و پاسخ قطعی نرسید", tpm.EvUnreachable: "مهلت تمام شد و سرور در دسترس نبود",
	tpm.EvConfirmStart: "ارسال فرمان تأیید (Confirm)", tpm.EvConfirmRetry: "پاسخی به درخواست تأیید نرسید، تلاش دوباره",
	tpm.EvConfirmed: "تأیید انجام شد", tpm.EvRefused: "سرور تأیید را نپذیرفت",
	tpm.EvCancelStart: "ارسال فرمان لغو (Cancel)", tpm.EvCancelRetry: "پاسخی به درخواست لغو نرسید، تلاش دوباره",
	tpm.EvCancelled: "لغو انجام شد",
}

func eventText(e api.Event) string {
	if e.Type == tpm.EvState {
		return "وضعیت تراکنش: " + stateNames[api.TxState(e.Detail)]
	}
	s := eventNames[e.Type]
	if e.Detail != "" && e.Type != tpm.EvRecovered {
		s += " (" + reason(e.Detail) + ")"
	}
	return s
}

// tone picks the colour of a badge.
func stateTone(s api.TxState) string {
	switch s {
	case api.TxConfirmed:
		return "good"
	case api.TxCancelled:
		return "bad"
	default:
		return "busy"
	}
}

func stepTone(s api.StepStatus) string {
	switch s {
	case api.StepConfirmed, api.StepHeld:
		return "good"
	case api.StepRejected, api.StepUnreachable, api.StepUnknown:
		return "bad"
	case api.StepCancelled, api.StepPending:
		return "idle"
	default:
		return "busy"
	}
}

func resultText(t api.Transaction) string {
	switch t.State {
	case api.TxConfirmed:
		return "هر سه رزرو با موفقیت تأیید شد."
	case api.TxCancelled:
		s := "رزرو انجام نشد و هیچ بلیط یا اتاقی برای شما رزرو نشده است."
		if t.FailedService != "" {
			s = serviceNames[t.FailedService] + ": " + reason(t.Reason) + ". " + s
		} else if t.Reason != "" {
			s = reason(t.Reason) + ". " + s
		}
		return s
	case api.TxCancelling:
		return "یکی از رزروها ناموفق بود. سامانه در حال لغو رزروهای دیگر است."
	default:
		return "درخواست شما در حال پردازش است."
	}
}

func offset(t api.Transaction, e api.Event) string {
	return fa(fmt.Sprintf("+%.1f ms", float64(e.At.Sub(t.CreatedAt).Microseconds())/1000))
}

func routeText(f api.FlightDetails) string {
	return catalog.Name(f.Origin) + " به " + catalog.Name(f.Destination)
}

var faultNames = map[api.FaultMode]string{
	api.FaultNormal: "عادی", api.FaultFail: "پاسخ ناموفق", api.FaultDelay: "تأخیر در پاسخ",
	api.FaultDropResponse: "قطع ارتباط پس از ثبت",
}

var faultModes = []api.FaultMode{api.FaultNormal, api.FaultFail, api.FaultDelay, api.FaultDropResponse}

var opNames = [][2]string{{"hold", "Hold"}, {"confirm", "Confirm"}, {"cancel", "Cancel"}}
