package fleet

// OsqueryAgentOptions is the osquery config under agent_options.config, the same struct
// the server validates agent options against.
type OsqueryAgentOptions = osqueryAgentOptions

// OsqueryCommandLineFlags is agent_options.command_line_flags, including the flags of
// every OS.
type OsqueryCommandLineFlags = osqueryCommandLineFlags
