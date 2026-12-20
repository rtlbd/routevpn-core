package ipam

// AllocateFleetLimited is AllocateFleet with the usable offsets narrowed
// to 2..limit+1, so that tests can exhaust the fleet pool cheaply.
var AllocateFleetLimited = allocateFleet
