package amap

import (
	"encoding/json"
	"strings"
)

type geoResponse struct {
	Status    string `json:"status"`
	Info      string `json:"info"`
	Infocode  string `json:"infocode"`
	Regeocode struct {
		FormattedAddress string          `json:"formatted_address"`
		AddressComponent json.RawMessage `json:"addressComponent"`
		Pois             []POI           `json:"pois"`
		Roads            []Road          `json:"roads"`
	} `json:"regeocode"`
}

// flexText 兼容高德“空字段返回 []”的行为：字符串、数字、字符串数组都取第一个非空值。
// 例如 pois[].tel、pois[].businessarea 在无值时会返回 []，用 string 直接解析会报
// "cannot unmarshal array into Go struct field ... of type string"。
type flexText string

func (f *flexText) UnmarshalJSON(b []byte) error {
	*f = flexText(rawText(b))
	return nil
}

// POI 是高德返回的感兴趣点，只保留地址展示需要的字段。
type POI struct {
	ID           string          `json:"id"`
	Name         flexText        `json:"name"`
	Type         flexText        `json:"type"`
	Address      flexText        `json:"address"`
	Location     flexText        `json:"location"`
	Distance     json.RawMessage `json:"distance"`
	Direction    flexText        `json:"direction"`
	Tel          flexText        `json:"tel"`
	BusinessArea flexText        `json:"businessarea"`
}

// Road 是高德返回的道路信息。
type Road struct {
	ID        string   `json:"id"`
	Name      flexText `json:"name"`
	Distance  flexText `json:"distance"`
	Direction flexText `json:"direction"`
}

type addressComponent struct {
	Country      string
	Province     string
	City         string
	Citycode     string
	District     string
	Adcode       string
	Township     string
	Towncode     string
	Neighborhood string
	Building     string
	Street       string
	Number       string
	Raw          json.RawMessage
}

func parseAddressComponent(raw json.RawMessage) addressComponent {
	out := addressComponent{Raw: raw}
	if len(raw) == 0 || string(raw) == "null" {
		return out
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return out
	}
	out.Country = rawText(m["country"])
	out.Province = rawText(m["province"])
	out.City = rawText(m["city"])
	out.Citycode = rawText(m["citycode"])
	out.District = rawText(m["district"])
	out.Adcode = rawText(m["adcode"])
	out.Township = rawText(m["township"])
	out.Towncode = rawText(m["towncode"])

	if n := parseNamed(m["neighborhood"]); n != "" {
		out.Neighborhood = n
	}
	if b := parseNamed(m["building"]); b != "" {
		out.Building = b
	}
	sn := parseStreetNumber(m["streetNumber"])
	out.Street = string(sn.Street)
	out.Number = string(sn.Number)
	return out
}

type named struct {
	Name string `json:"name"`
}

func parseNamed(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var n named
	if err := json.Unmarshal(raw, &n); err == nil {
		return strings.TrimSpace(n.Name)
	}
	var arr []named
	if err := json.Unmarshal(raw, &arr); err == nil && len(arr) > 0 {
		return strings.TrimSpace(arr[0].Name)
	}
	return ""
}

type streetNumber struct {
	Street    flexText `json:"street"`
	Number    flexText `json:"number"`
	Direction flexText `json:"direction"`
	Distance  flexText `json:"distance"`
	Location  flexText `json:"location"`
}

func parseStreetNumber(raw json.RawMessage) streetNumber {
	if len(raw) == 0 || string(raw) == "null" {
		return streetNumber{}
	}
	var one streetNumber
	if err := json.Unmarshal(raw, &one); err == nil && (one.Street != "" || one.Number != "") {
		return one
	}
	var many []streetNumber
	if err := json.Unmarshal(raw, &many); err == nil && len(many) > 0 {
		return many[0]
	}
	return streetNumber{}
}

// rawText 兼容高德“空字段返回 []”的行为：字符串、数字、字符串数组都取第一个非空值。
func rawText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" || s == `""` || s == "[]" {
		return ""
	}

	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return strings.TrimSpace(str)
	}

	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err == nil {
		for _, item := range arr {
			if v := rawText(item); v != "" {
				return v
			}
		}
		return ""
	}

	var num json.Number
	if err := json.Unmarshal(raw, &num); err == nil {
		return num.String()
	}
	return ""
}
