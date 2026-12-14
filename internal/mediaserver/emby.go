package mediaserver

// Emby shares Jellyfin's wire contract for the two calls this package
// makes — POST /Library/MediaUpdated for a targeted path notification
// and GET /Items with MediaSources for catalogue reads, token in
// X-Emby-Token. The refresh/observe ops and the parser live with the
// Jellyfin family; what differs is only the configured kind, recorded
// on every outcome so an Emby observation is never read as Jellyfin.
