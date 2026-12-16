package geo

// centroids maps ISO 3166-1 alpha-2 codes to an approximate geographic
// centre of the country or territory, used when the client's latitude and
// longitude are not known (ADR-0040 §2) and as a node's position when its
// own is not set (ADR-0040 §3).
//
// Source and accuracy: approximate centres in the style of the "Geographic
// coordinates" entries of the CIA World Factbook (a US government work in
// the public domain), rounded to about a tenth of a degree. For small
// territories the point is the main island or town. A centroid is a coarse
// guess for large countries (US, RU, CA, BR, IN, CN, AU); the latitude and
// longitude headers fix that when Cloudflare sends them. A few hundred
// kilometres of error is acceptable here: placement compares regions whose
// estimated round trips differ by tens of milliseconds.
//
// The table holds the 249 officially assigned codes plus XK (Kosovo), a
// user-assigned code that Cloudflare uses. It is read-only: never write to
// it.
var centroids = map[string]Point{
	"AD": {42.5, 1.5},     // Andorra
	"AE": {24.0, 54.0},    // United Arab Emirates
	"AF": {33.0, 65.0},    // Afghanistan
	"AG": {17.1, -61.8},   // Antigua and Barbuda
	"AI": {18.2, -63.2},   // Anguilla
	"AL": {41.0, 20.0},    // Albania
	"AM": {40.0, 45.0},    // Armenia
	"AO": {-12.5, 18.5},   // Angola
	"AQ": {-75.0, 0.0},    // Antarctica
	"AR": {-34.0, -64.0},  // Argentina
	"AS": {-14.3, -170.7}, // American Samoa
	"AT": {47.3, 13.3},    // Austria
	"AU": {-27.0, 133.0},  // Australia
	"AW": {12.5, -70.0},   // Aruba
	"AX": {60.1, 19.9},    // Aland Islands
	"AZ": {40.5, 47.5},    // Azerbaijan
	"BA": {44.0, 18.0},    // Bosnia and Herzegovina
	"BB": {13.2, -59.5},   // Barbados
	"BD": {24.0, 90.0},    // Bangladesh
	"BE": {50.8, 4.0},     // Belgium
	"BF": {13.0, -2.0},    // Burkina Faso
	"BG": {43.0, 25.0},    // Bulgaria
	"BH": {26.0, 50.6},    // Bahrain
	"BI": {-3.5, 30.0},    // Burundi
	"BJ": {9.5, 2.3},      // Benin
	"BL": {17.9, -62.8},   // Saint Barthelemy
	"BM": {32.3, -64.8},   // Bermuda
	"BN": {4.5, 114.7},    // Brunei
	"BO": {-17.0, -65.0},  // Bolivia
	"BQ": {12.2, -68.3},   // Bonaire, Sint Eustatius and Saba
	"BR": {-10.0, -55.0},  // Brazil
	"BS": {24.2, -76.0},   // Bahamas
	"BT": {27.5, 90.5},    // Bhutan
	"BV": {-54.4, 3.4},    // Bouvet Island
	"BW": {-22.0, 24.0},   // Botswana
	"BY": {53.0, 28.0},    // Belarus
	"BZ": {17.2, -88.8},   // Belize
	"CA": {60.0, -95.0},   // Canada
	"CC": {-12.2, 96.8},   // Cocos (Keeling) Islands
	"CD": {0.0, 25.0},     // Congo, Democratic Republic
	"CF": {7.0, 21.0},     // Central African Republic
	"CG": {-1.0, 15.0},    // Congo
	"CH": {47.0, 8.0},     // Switzerland
	"CI": {8.0, -5.0},     // Cote d'Ivoire
	"CK": {-21.2, -159.8}, // Cook Islands
	"CL": {-30.0, -71.0},  // Chile
	"CM": {6.0, 12.0},     // Cameroon
	"CN": {35.0, 105.0},   // China
	"CO": {4.0, -72.0},    // Colombia
	"CR": {10.0, -84.0},   // Costa Rica
	"CU": {21.5, -80.0},   // Cuba
	"CV": {16.0, -24.0},   // Cabo Verde
	"CW": {12.2, -69.0},   // Curacao
	"CX": {-10.5, 105.7},  // Christmas Island
	"CY": {35.0, 33.0},    // Cyprus
	"CZ": {49.8, 15.5},    // Czechia
	"DE": {51.0, 9.0},     // Germany
	"DJ": {11.5, 43.0},    // Djibouti
	"DK": {56.0, 10.0},    // Denmark
	"DM": {15.4, -61.3},   // Dominica
	"DO": {19.0, -70.7},   // Dominican Republic
	"DZ": {28.0, 3.0},     // Algeria
	"EC": {-2.0, -77.5},   // Ecuador
	"EE": {59.0, 26.0},    // Estonia
	"EG": {27.0, 30.0},    // Egypt
	"EH": {24.5, -13.0},   // Western Sahara
	"ER": {15.0, 39.0},    // Eritrea
	"ES": {40.0, -4.0},    // Spain
	"ET": {8.0, 38.0},     // Ethiopia
	"FI": {64.0, 26.0},    // Finland
	"FJ": {-18.0, 178.0},  // Fiji
	"FK": {-51.8, -59.0},  // Falkland Islands
	"FM": {6.9, 158.2},    // Micronesia
	"FO": {62.0, -7.0},    // Faroe Islands
	"FR": {46.0, 2.0},     // France (metropolitan)
	"GA": {-1.0, 11.8},    // Gabon
	"GB": {54.0, -2.0},    // United Kingdom
	"GD": {12.1, -61.7},   // Grenada
	"GE": {42.0, 43.5},    // Georgia
	"GF": {4.0, -53.0},    // French Guiana
	"GG": {49.5, -2.6},    // Guernsey
	"GH": {8.0, -2.0},     // Ghana
	"GI": {36.1, -5.4},    // Gibraltar
	"GL": {72.0, -40.0},   // Greenland
	"GM": {13.5, -15.5},   // Gambia
	"GN": {11.0, -10.0},   // Guinea
	"GP": {16.2, -61.6},   // Guadeloupe
	"GQ": {2.0, 10.0},     // Equatorial Guinea
	"GR": {39.0, 22.0},    // Greece
	"GS": {-54.5, -37.0},  // South Georgia and the South Sandwich Islands
	"GT": {15.5, -90.2},   // Guatemala
	"GU": {13.4, 144.8},   // Guam
	"GW": {12.0, -15.0},   // Guinea-Bissau
	"GY": {5.0, -59.0},    // Guyana
	"HK": {22.3, 114.2},   // Hong Kong
	"HM": {-53.1, 72.5},   // Heard Island and McDonald Islands
	"HN": {15.0, -86.5},   // Honduras
	"HR": {45.2, 15.5},    // Croatia
	"HT": {19.0, -72.4},   // Haiti
	"HU": {47.0, 20.0},    // Hungary
	"ID": {-5.0, 120.0},   // Indonesia
	"IE": {53.0, -8.0},    // Ireland
	"IL": {31.5, 34.8},    // Israel
	"IM": {54.2, -4.5},    // Isle of Man
	"IN": {20.0, 77.0},    // India
	"IO": {-6.0, 71.5},    // British Indian Ocean Territory
	"IQ": {33.0, 44.0},    // Iraq
	"IR": {32.0, 53.0},    // Iran
	"IS": {65.0, -18.0},   // Iceland
	"IT": {42.8, 12.8},    // Italy
	"JE": {49.2, -2.1},    // Jersey
	"JM": {18.2, -77.5},   // Jamaica
	"JO": {31.0, 36.0},    // Jordan
	"JP": {36.0, 138.0},   // Japan
	"KE": {1.0, 38.0},     // Kenya
	"KG": {41.0, 75.0},    // Kyrgyzstan
	"KH": {13.0, 105.0},   // Cambodia
	"KI": {1.4, 173.0},    // Kiribati (Tarawa)
	"KM": {-12.2, 44.2},   // Comoros
	"KN": {17.3, -62.7},   // Saint Kitts and Nevis
	"KP": {40.0, 127.0},   // Korea, North
	"KR": {37.0, 127.5},   // Korea, South
	"KW": {29.3, 47.6},    // Kuwait
	"KY": {19.5, -80.5},   // Cayman Islands
	"KZ": {48.0, 68.0},    // Kazakhstan
	"LA": {18.0, 105.0},   // Laos
	"LB": {33.8, 35.8},    // Lebanon
	"LC": {13.9, -61.0},   // Saint Lucia
	"LI": {47.2, 9.5},     // Liechtenstein
	"LK": {7.0, 81.0},     // Sri Lanka
	"LR": {6.5, -9.5},     // Liberia
	"LS": {-29.5, 28.5},   // Lesotho
	"LT": {56.0, 24.0},    // Lithuania
	"LU": {49.8, 6.2},     // Luxembourg
	"LV": {57.0, 25.0},    // Latvia
	"LY": {25.0, 17.0},    // Libya
	"MA": {32.0, -5.0},    // Morocco
	"MC": {43.7, 7.4},     // Monaco
	"MD": {47.0, 29.0},    // Moldova
	"ME": {42.5, 19.3},    // Montenegro
	"MF": {18.1, -63.0},   // Saint Martin (French part)
	"MG": {-20.0, 47.0},   // Madagascar
	"MH": {9.0, 168.0},    // Marshall Islands
	"MK": {41.8, 22.0},    // North Macedonia
	"ML": {17.0, -4.0},    // Mali
	"MM": {22.0, 98.0},    // Myanmar
	"MN": {46.0, 105.0},   // Mongolia
	"MO": {22.2, 113.5},   // Macao
	"MP": {15.2, 145.8},   // Northern Mariana Islands
	"MQ": {14.7, -61.0},   // Martinique
	"MR": {20.0, -12.0},   // Mauritania
	"MS": {16.8, -62.2},   // Montserrat
	"MT": {35.9, 14.4},    // Malta
	"MU": {-20.3, 57.6},   // Mauritius
	"MV": {3.2, 73.0},     // Maldives
	"MW": {-13.5, 34.0},   // Malawi
	"MX": {23.0, -102.0},  // Mexico
	"MY": {2.5, 112.5},    // Malaysia
	"MZ": {-18.2, 35.0},   // Mozambique
	"NA": {-22.0, 17.0},   // Namibia
	"NC": {-21.5, 165.5},  // New Caledonia
	"NE": {16.0, 8.0},     // Niger
	"NF": {-29.0, 168.0},  // Norfolk Island
	"NG": {10.0, 8.0},     // Nigeria
	"NI": {13.0, -85.0},   // Nicaragua
	"NL": {52.5, 5.8},     // Netherlands
	"NO": {62.0, 10.0},    // Norway
	"NP": {28.0, 84.0},    // Nepal
	"NR": {-0.5, 166.9},   // Nauru
	"NU": {-19.0, -169.9}, // Niue
	"NZ": {-41.0, 174.0},  // New Zealand
	"OM": {21.0, 57.0},    // Oman
	"PA": {9.0, -80.0},    // Panama
	"PE": {-10.0, -76.0},  // Peru
	"PF": {-17.6, -149.4}, // French Polynesia (Tahiti)
	"PG": {-6.0, 147.0},   // Papua New Guinea
	"PH": {13.0, 122.0},   // Philippines
	"PK": {30.0, 70.0},    // Pakistan
	"PL": {52.0, 20.0},    // Poland
	"PM": {46.8, -56.3},   // Saint Pierre and Miquelon
	"PN": {-25.1, -130.1}, // Pitcairn
	"PR": {18.2, -66.5},   // Puerto Rico
	"PS": {32.0, 35.2},    // Palestine
	"PT": {39.5, -8.0},    // Portugal
	"PW": {7.5, 134.5},    // Palau
	"PY": {-23.0, -58.0},  // Paraguay
	"QA": {25.5, 51.2},    // Qatar
	"RE": {-21.1, 55.5},   // Reunion
	"RO": {46.0, 25.0},    // Romania
	"RS": {44.0, 21.0},    // Serbia
	"RU": {60.0, 100.0},   // Russia
	"RW": {-2.0, 30.0},    // Rwanda
	"SA": {25.0, 45.0},    // Saudi Arabia
	"SB": {-8.0, 159.0},   // Solomon Islands
	"SC": {-4.6, 55.7},    // Seychelles
	"SD": {15.0, 30.0},    // Sudan
	"SE": {62.0, 15.0},    // Sweden
	"SG": {1.4, 103.8},    // Singapore
	"SH": {-15.9, -5.7},   // Saint Helena, Ascension and Tristan da Cunha
	"SI": {46.1, 14.8},    // Slovenia
	"SJ": {78.0, 20.0},    // Svalbard and Jan Mayen
	"SK": {48.7, 19.5},    // Slovakia
	"SL": {8.5, -11.5},    // Sierra Leone
	"SM": {43.9, 12.4},    // San Marino
	"SN": {14.0, -14.0},   // Senegal
	"SO": {6.0, 46.0},     // Somalia
	"SR": {4.0, -56.0},    // Suriname
	"SS": {7.0, 30.0},     // South Sudan
	"ST": {1.0, 7.0},      // Sao Tome and Principe
	"SV": {13.8, -88.9},   // El Salvador
	"SX": {18.0, -63.1},   // Sint Maarten (Dutch part)
	"SY": {35.0, 38.0},    // Syria
	"SZ": {-26.5, 31.5},   // Eswatini
	"TC": {21.8, -71.6},   // Turks and Caicos Islands
	"TD": {15.0, 19.0},    // Chad
	"TF": {-49.3, 69.2},   // French Southern Territories (Kerguelen)
	"TG": {8.0, 1.2},      // Togo
	"TH": {15.0, 100.0},   // Thailand
	"TJ": {39.0, 71.0},    // Tajikistan
	"TK": {-9.0, -172.0},  // Tokelau
	"TL": {-8.8, 125.9},   // Timor-Leste
	"TM": {40.0, 60.0},    // Turkmenistan
	"TN": {34.0, 9.0},     // Tunisia
	"TO": {-20.0, -175.0}, // Tonga
	"TR": {39.0, 35.0},    // Turkey
	"TT": {10.7, -61.3},   // Trinidad and Tobago
	"TV": {-8.0, 178.0},   // Tuvalu
	"TW": {23.5, 121.0},   // Taiwan
	"TZ": {-6.0, 35.0},    // Tanzania
	"UA": {49.0, 32.0},    // Ukraine
	"UG": {1.0, 32.0},     // Uganda
	"UM": {19.3, 166.6},   // United States Minor Outlying Islands (Wake)
	"US": {38.0, -97.0},   // United States (contiguous)
	"UY": {-33.0, -56.0},  // Uruguay
	"UZ": {41.0, 64.0},    // Uzbekistan
	"VA": {41.9, 12.5},    // Holy See
	"VC": {13.2, -61.2},   // Saint Vincent and the Grenadines
	"VE": {8.0, -66.0},    // Venezuela
	"VG": {18.5, -64.5},   // Virgin Islands (British)
	"VI": {18.3, -64.8},   // Virgin Islands (U.S.)
	"VN": {16.2, 107.8},   // Viet Nam
	"VU": {-16.0, 167.0},  // Vanuatu
	"WF": {-13.3, -176.2}, // Wallis and Futuna
	"WS": {-13.6, -172.3}, // Samoa
	"XK": {42.6, 20.9},    // Kosovo (user-assigned code used by Cloudflare)
	"YE": {15.0, 48.0},    // Yemen
	"YT": {-12.8, 45.2},   // Mayotte
	"ZA": {-29.0, 24.0},   // South Africa
	"ZM": {-15.0, 30.0},   // Zambia
	"ZW": {-20.0, 30.0},   // Zimbabwe
}
