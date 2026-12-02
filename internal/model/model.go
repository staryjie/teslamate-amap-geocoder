package model

import "time"

// Address 对应 TeslaMate 的 addresses 表。
// 只填 TeslaMate 认识的字段；高德特有的信息放进 Raw。
type Address struct {
	ID            int64
	DisplayName   string
	Name          string
	HouseNumber   string
	Road          string
	Neighbourhood string
	City          string
	County        string
	Postcode      string
	State         string
	StateDistrict string
	Country       string
	Latitude      float64
	Longitude     float64
	OSMID         int64
	OSMType       string
	Raw           []byte
}

// Drive 是地址修复所需的行程字段。
type Drive struct {
	ID              int64
	CarID           int64
	StartDate       time.Time
	EndDate         *time.Time
	StartPositionID *int64
	EndPositionID   *int64
	StartAddressID  *int64
	EndAddressID    *int64
	StartLat        *float64
	StartLng        *float64
	EndLat          *float64
	EndLng          *float64
	StartOSMType    *string
	EndOSMType      *string
}

// Charging 是地址修复所需的充电记录字段。
type Charging struct {
	ID         int64
	CarID      int64
	StartDate  time.Time
	EndDate    *time.Time
	PositionID *int64
	AddressID  *int64
	Lat        *float64
	Lng        *float64
	OSMType    *string
}
