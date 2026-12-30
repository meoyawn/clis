package service

const Name = "dns-shop"
const Origin = "https://www.dns-shop.ru"
const APIOrigin = "https://restapi.dns-shop.ru"

// ProtectionCookie is the Qrator session cookie the storefront requires.
const ProtectionCookie = "qrator_jsid2"

// Only anonymous protection, city and language cookies are imported.
var cookieNames = []string{"qrator_jsid", "qrator_jsid2", "qrator_jsr", "qrator_ssid2", "current_path", "city_path", "lang"}
