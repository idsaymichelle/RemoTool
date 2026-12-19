//go:build !windows

package main

func tkStartupScan() []tkStartup                 { return nil }
func tkStartupApprove(tkStartup, bool) string    { return "Windows only" }
func tkSvcList() []tkSvc                         { return nil }
func tkSvcInfo(string) tkSvcDetail               { return tkSvcDetail{} }
func tkSvcAct(string, string) string             { return "Windows only" }
func tkSvcSetStart(string, uint32) string        { return "Windows only" }
func tkNetTables() (tcp, udp []tkConn)           { return nil, nil }
func tkProcIO(int) (r, w uint64, ok bool)        { return 0, 0, false }
func tkSysCounts() (procs, threads, handles int) { return 0, 0, 0 }
