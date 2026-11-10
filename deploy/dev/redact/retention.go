// Retained diagnostics for one protected synthetic acquisition. The finite map
// and every artifact schema are normative in references/closure-contracts.md;
// this file is the one executable validator and encoder of both. The shell
// lifecycle is a producer and may not supply an arbitrary boundary string.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	retainSchema         = 1
	retainHostLeaves     = 618
	retainChildLeaves    = 95
	retainTotalLeaves    = 713
	retainMaxRecord      = 2048
	retainMaxEvents      = 256
	retainMaxEventsBytes = 262144
	retainMaxIdentity    = 8192
	retainMaxTerminal    = 16384
	retainMaxGeneration  = 10000000
	retainMaxOperation   = 10000000
	retainMaxName        = 128
)

// retentionRow is one annex table row. stages, resources and checks are
// comma/semicolon cells; expansion is the only way a boundary ID is legal.
type retentionRow struct {
	Family    string
	Stages    string
	Resources string
	Emitter   string
	Predicate string
	Checks    string
	Decision  string
}

type retentionLeaf struct {
	Family    string
	Stage     string
	Resource  string
	Emitter   string
	Predicate string
	Check     string
	Decision  string
}

func (l retentionLeaf) ID() string {
	return l.Family + ":" + l.Stage + ":" + l.Resource + ":" + l.Emitter + ":" + l.Predicate + ":" + l.Check
}

const retentionMapTSV = `BD-ARTIFACT	prepare	diagnostics	open	rooted_owner	identity=wrong owner/type/link/root	identity
BD-ARTIFACT	prepare	diagnostics	create	exclusive_directory	write=exclusive directory creation fails	prepare
BD-ARTIFACT	prepare	diagnostics	initialize	identity	write=initial identity complete-write fails; sync=identity file or creation durability fails	retain
BD-ARTIFACT	prepare	diagnostics	initialize	terminal	write=initial in-flight terminal complete-write fails; sync=terminal file or creation durability fails	retain
BD-DATA-ROOT	prepare	run	create	directory	write=fresh run creation fails	prepare
BD-DATA-ROOT	prepare	work	create	directory	write=fresh work creation fails	prepare
BD-DATA-ROOT	prepare	run	stat	device_inode	read=run stat fails; shape=run device/inode result malformed	access
BD-DATA-ROOT	prepare	work	stat	device_inode	read=work stat fails; shape=work device/inode result malformed	access
BD-DATA-OWNER	prepare	ownership_tar	produce	directory_entry	write=tar preparation fails; status=tar producer result missing/nonzero	prepare
BD-DATA-OWNER	prepare	work	docker_cp	ownership_apply	status=daemon ownership-copy fails	prepare
BD-DATA-OWNER	prepare	work	stat	owner_mode_inode	read=stat fails; shape=result malformed; identity=uid/mode/device/inode differs	identity
BD-DATA-OWNER	prepare	work	find	initially_empty	read=scan fails; bounds=successful scan finds an entry	prepare
BD-DATA-OWNER	prepare	run	stat	same_parent	read=parent stat fails; identity=parent changed	identity
BD-CREATE	prepare	measured	create	container	status=docker create fails; read=create receipt unreadable; shape=receipt not full container ID	prepare
BD-CREATE	prepare	measured	inspect	ownership	read=identity inspect fails; identity=name/label/image/ID differs	identity
BD-CREATE	prepare	measured	inspect	log_driver	read=log-driver inspect fails; identity=effective driver is not none	prepare
BD-ENV	prepare	measured	inspect	effective	read=effective env inspect fails; bounds=effective env empty	prepare
BD-ENV	prepare	image	inspect	declared	read=image env inspect fails	prepare
BD-ENV	prepare	measured	validate	extra_literal	identity=effective line absent from literal/image allowlist	prepare
BD-ENV	prepare	measured	validate	missing_literal	identity=required literal absent or replaced	prepare
BD-INPUTS	prepare	input_manifest	docker_cp	copy	status=copy fails	prepare
BD-INPUTS	prepare	input_manifest	validate	regular_file	identity=missing/nonregular/link	identity
BD-INPUTS	prepare	input_manifest	hash	digest	read=hash input cannot be read; shape=hash not canonical SHA-256	prepare
BD-STORAGE	before,during_live,during_final,after	config,work	df	backing	read=df command fails; shape=source/fstype row is not exactly two fields	access
BD-STORAGE	before,during_live,during_final,after	config,work	classify	filesystem	bounds=filesystem neither ext4 nor XFS	eligibility
BD-STORAGE	before,during_live,during_final,after	config,work	nvme	source_name	shape=source not valid bounded /dev name	parser
BD-STORAGE	before,during_live,during_final,after	config,work	nvme	sys_block	read=source block directory unavailable	access
BD-STORAGE	before,during_live,during_final,after	config,work	nvme	slave_list	read=slave enumeration fails; bounds=present slave directory has no resolvable members	access
BD-STORAGE	before,during_live,during_final,after	config,work	nvme	member_directory	read=enumerated member directory unavailable	access
BD-STORAGE	before,during_live,during_final,after	config,work	readlink	member_disk	read=member canonical resolution fails; bounds=resolved disk set empty	access
BD-STORAGE	before,during_live,during_final,after	config,work	rotational	attribute	read=rotational attribute unavailable or unreadable	access
BD-STORAGE	before,during_live,during_final,after	config,work	device_link	attribute	identity=device link absent/not symlink; read=device target resolution fails; bounds=resolved device absent	access
BD-STORAGE	before,during_live,during_final,after	config,work	classify	nvme_local	bounds=successfully observed backing is rotational, remote or non-NVMe	eligibility
BD-CONFIG-STAT	before,during_live,during_final,after	config	stat	device_inode	read=config stat fails; shape=config identity malformed; identity=identity differs from captured config	identity
BD-CONFIG-SCAN	before,during_live,during_final,after	config	find	empty	read=directory scan fails; bounds=successful scan finds entry	eligibility
BD-DATA-IDENTITY	before,during_live,during_final,after	work	stat	owner_mode_inode	read=work stat fails; shape=field count/mode malformed; identity=device/inode differs; bounds=uid/write/group/other permissions ineligible	identity
BD-DATA-IDENTITY	before,during_live,during_final,after	run	stat	parent	read=parent stat fails; identity=parent differs	identity
BD-DATA-IDENTITY	before	work	find	empty	read=initial work scan fails; bounds=successful scan finds entry	identity
BD-MOUNTS	prepare,before,during_live,during_final,after	measured	inspect	mount_set	read=mount inspect fails; identity=exact config/work bind set or RW flags differ	identity
BD-MOUNTS	prepare,before,during_live,during_final,after	measured	inspect	running_pid	read=state inspect fails; shape=state/PID result malformed	access
BD-MOUNTS	prepare,before,during_live,during_final,after	work	proc_stat	mounted_identity	read=live proc-root stat fails after recheck; identity=mounted work identity differs	identity
BD-MOUNTS	prepare,before,during_live,during_final,after	measured	recheck	vanished_state	read=second state inspect fails; shape=second state malformed	access
BD-CGROUP	running_proof	measured	inspect	pid_state	read=state read fails; shape=state/PID malformed; bounds=no running positive PID within existing bounded startup wait	access
BD-CGROUP	running_proof	measured	proc_read	container_group	read=live cgroup cannot be read; identity=container ID absent from task cgroup	identity
BD-CONFIG-STAT	running_proof	config	proc_stat	mounted_identity	read=proc-root config stat fails; identity=mounted config differs	identity
BD-PROC-VIEW	before,during_live,during_final,after	mountinfo	scan_pre	whole_proc	read=mount table unavailable; identity=masked/restricted/nonunique proc view	identity
BD-PROC-VIEW	before,during_live,during_final,after	mountinfo	scan_post	whole_proc	read=mount table unavailable; identity=masked/restricted/nonunique proc view	identity
BD-TASK-SCAN	before,during_live,during_final,after	task_list	find	enumeration	status=find timeout/unexpected result; shape=nonzero find without classified diagnostic	access
BD-TASK-SCAN	before,during_live,during_final,after	find_diagnostic	classify	live_ancestor	status=diagnostic establishes unreadable live status/ancestor	access
BD-TASK-SCAN	before,during_live,during_final,after	scanner_stat	read	parent_identity	read=scanner self-stat unavailable; shape=scanner parent cannot be parsed	parser
BD-TASK-SCAN	before,during_live,during_final,after	task_status	read	complete_live	read=live status read exhausts bounded retries; shape=required task identity/state fields incomplete	access
BD-AFFINITY	before,during_live,during_final,after	task_status	parse	allowed_list	shape=live task allowed-list malformed or absent	parser
BD-CGROUP	before,during_live,during_final,after	process_cgroup	read	container_membership	read=live process cgroup exhausts bounded retries; shape=membership representation unusable	access
BD-CGROUP	before,during_live,during_final,after	thread_cgroup	read	cpuset_membership	read=live thread cgroup exhausts bounded retries; shape=cpuset membership unusable	access
BD-CGROUP	before,during_live,during_final,after	effective_cpuset	read	ancestor_value	read=existing effective cpuset unreadable; shape=read effective list unusable	access
BD-AFFINITY	before,during_live,during_final,after	task_stat	read	sibling_running	read=live stat exhausts bounded retries; shape=whole-record state/CPU fields incomplete	access
BD-TASK-SCAN	before,during_live,during_final,after	overlap_result	parse	aggregate	shape=not four numeric fields or no positive seen count	parser
BD-TASK-SCAN	before,during_live,during_final,after	kernel_tasks	loadavg	total	read=total read fails; shape=kernel total not numeric; bounds=97-percent completeness bound fails after bounded rescans	access
BD-AFFINITY	before,during_live,during_final,after	foreign_tasks	classify	reserved_overlap	bounds=observed foreign runnable/allowed or sibling overlap is ineligible	eligibility
BD-LOADAVG	before,during_live,during_final,after	host_load	awk	load_milli	read=load read fails; shape=load value unusable	access
BD-MEMINFO	before,during_live,during_final,after	host_memory	awk	available_kib	read=meminfo read fails; shape=MemAvailable absent/unusable	access
BD-VMSTAT	before,during_live,during_final,after	host_swap	awk	swap_in	read=vmstat read fails for swap-in; shape=pswpin absent/unusable	access
BD-VMSTAT	before,during_live,during_final,after	host_swap	awk	swap_out	read=vmstat read fails for swap-out; shape=pswpout absent/unusable	access
BD-VMSTAT	during_live,during_final,after	host_swap	compare	swap_delta	bounds=observed swap counters change or regress	eligibility
BD-ENCODE	before,during_live,during_final,after	clock	date	unix_seconds	read=clock read fails; shape=clock value unusable	access
BD-ENCODE	before,during_live,during_final,after	observation	append	complete_line	write=complete validated observation append fails	protocol
BD-STATE	static	measured	inspect	container_id	read=ID inspect fails; shape=ID not full lowercase hex	identity
BD-STATE	static	measured	inspect	limits	read=limits inspect fails; shape=memory/swap/cpuset fields malformed; bounds=effective limits ineligible	eligibility
BD-CONFIG-STAT	static	config	stat	initial_identity	read=stat fails; shape=initial device/inode malformed	identity
BD-TOPOLOGY	static,encode_before,encode_during,encode_after	cores_scratch	write	initialize	write=core accumulator create/truncate fails	protocol
BD-TOPOLOGY	static,encode_before,encode_during,encode_after	nodes_scratch	write	initialize	write=node accumulator create/truncate fails	protocol
BD-TOPOLOGY	static,encode_before,encode_during,encode_after	cpu_package	read	package_id	read=package read fails; shape=package ID unusable	access
BD-TOPOLOGY	static,encode_before,encode_during,encode_after	cpu_core	read	core_id	read=core read fails; shape=core ID unusable	access
BD-TOPOLOGY	static,encode_before,encode_during,encode_after	cpu_siblings	read	sibling_list	read=sibling list read fails; shape=CPU-list parser refuses it	access
BD-TOPOLOGY	static,encode_before,encode_during,encode_after	cores_scratch	append	package_core	write=core accumulator append fails	protocol
BD-TOPOLOGY	static,encode_before,encode_during,encode_after	cpu_nodes	find	numa_membership	read=node enumeration fails; shape=NUMA membership unusable	access
BD-TOPOLOGY	static,encode_before,encode_during,encode_after	cores_scratch	aggregate	unique_cores	read=core aggregation fails; shape=aggregate unusable	protocol
BD-TOPOLOGY	static,encode_before,encode_during,encode_after	nodes_scratch	aggregate	unique_nodes	read=node aggregation fails; shape=aggregate unusable	protocol
BD-TOPOLOGY	static,encode_before,encode_during,encode_after	reserved_set	classify	reference_shape	bounds=physical core/SMT/NUMA shape ineligible	eligibility
BD-ENCODE	encode_before,encode_during,encode_after	observation	read	stage_input	read=observation file unavailable; shape=line width/numeric/filesystem fields malformed; bounds=no observation	protocol
BD-ENCODE	encode_before,encode_during,encode_after	host_record	write	canonical_record	write=record serialization/output fails	protocol
BD-OUTPUT	terminal	attached_stream	redact	cap	bounds=raw/emitted output cap exceeded; read=redactor read fails; write=redactor sink fails	terminal
BD-STATE	terminal	producer_status	read	attached_status	read=status file unreadable; shape=status missing/nonnumeric	terminal
BD-STATE	terminal	measured	inspect	exit_state	read=terminal inspect fails; shape=state/exit malformed; identity=attach and terminal statuses disagree outside existing timeout rule	terminal
BD-TIMEOUT	terminal	measured	deadline	whole_invocation	status=host deadline fired	terminal
BD-SIGNAL	terminal	runner	signal	catchable	status=HUP/INT/TERM handled with original safe signal reason	terminal
BD-CHILD	terminal	measured	exit	nonzero	status=nonzero child without validated child leaf	terminal
BD-CHILD-DIAG	diagnostic	child_envelope	docker_cp	transfer	status=diagnostic copy fails; read=copy status unavailable	transport
BD-CHILD-DIAG	diagnostic	child_envelope	tar	single_regular	shape=wrong/missing/multiple/nonregular/linked member; bounds=diagnostic exceeds 8192 bytes	transport
BD-CHILD-DIAG	diagnostic	child_envelope	redact	stream	status=diagnostic producer/sink nonzero; read=producer/sink status unavailable	transport
BD-CHILD-DIAG	diagnostic	child_envelope	validate	canonical	shape=malformed/schema/unknown/duplicate/trailing/missing fields; identity=acquisition identity or declared tuple mismatch	transport
BD-STATE	terminal	sampler	join	completed	status=sampler terminal status unavailable; identity=failed sampler lacks its exact persisted leaf	terminal
BD-STATE	terminal	sampler	stop	stop_file	write=sampler stop request cannot be written	terminal
BD-STOP	terminal_stop,cleanup	measured	kill	owned_stop	status=owned kill fails	cleanup
BD-STOP	terminal_stop,cleanup	measured	wait	owned_terminal	status=bounded wait fails; shape=wait status malformed	cleanup
BD-REMOVE	cleanup	measured,helper	inspect	ownership	read=identity inspect fails; identity=ID/name/label/image mismatch	identity
BD-REMOVE	cleanup	measured,helper	inspect	terminal	read=state inspect fails; shape=state/exit malformed or not confirmed terminal	cleanup
BD-STOP	cleanup	helper	kill	owned_stop	status=owned helper kill fails	cleanup
BD-STOP	cleanup	helper	wait	owned_terminal	status=helper wait fails; shape=helper wait result malformed	cleanup
BD-REMOVE	cleanup	measured,helper	recheck	ownership	read=final identity inspect fails; identity=final identity differs	identity
BD-REMOVE	cleanup	measured,helper	remove	container	status=checked remove fails	cleanup
BD-REMOVE	cleanup	measured,helper	list	absent	read=absence query fails; identity=container not confirmed absent	cleanup
BD-CLEAN-IDENTITY	cleanup	run,work	stat	retained_identity	read=stat fails; identity=directory/link/device/inode mismatch	identity
BD-CLEAN-IDENTITY	cleanup	measured	list	absent_before_work	read=absence read fails; identity=measured container not confirmed absent	cleanup
BD-CLEAN-HELPER	cleanup	helper	create	container	status=helper create fails; read=receipt unavailable; shape=receipt malformed	cleanup
BD-CLEAN-HELPER	cleanup	helper	bind	ownership	read=bind inspection fails; identity=helper identity differs	identity
BD-CLEAN-HELPER	cleanup	helper	inspect	effective_policy	read=policy inspect fails; identity=user/log/mount policy differs	identity
BD-CLEAN-HELPER	cleanup	helper	start	erase_after_success	status=bounded attached helper fails	cleanup
BD-CLEAN-HELPER	cleanup	helper	inspect	successful_exit	read=helper terminal inspect fails; status=helper not exited zero	cleanup
BD-CLEAN-RMDIR	cleanup	work,run	rmdir	empty_owned	status=owned empty-directory removal fails	cleanup
BD-SAMPLES	export	sample_tar	docker_cp	source	status=sample copy fails; read=copy result unavailable	transport
BD-SAMPLES	export	copy_diagnostic	cap	raw_bound	status=bounded diagnostic producer fails; bounds=diagnostic cap exceeded	transport
BD-SAMPLES	export	copy_diagnostic	classify	missing_token	status=classifier fails	transport
BD-SAMPLES	export	copy_diagnostic	redact	safe_sink	status=redactor/sink fails; read=independent status unavailable	transport
BD-SAMPLES	export	sample_tar	validate	entry	shape=member type/name/count/size syntax invalid; bounds=raw sample size exceeds 32 MiB	transport
BD-SAMPLES	export	sample_payload	redact	safe_sink	status=payload sink fails; bounds=raw/emitted payload cap exceeded; read=payload sink status unavailable	transport
BD-SAMPLES	export	sample_tar	validate	callback	shape=callback absent/duplicated or listing not exactly one; status=tar producer nonzero	transport
BD-SAMPLES	export	staging	mkdir	private	write=staging directories cannot be created	transport
BD-HOST-RECORDS	publish	before_record,during_record,after_record	size	bounded	read=record size cannot be read; shape=size malformed; bounds=record exceeds 64 KiB	publish
BD-PUBLISH	publish	run	stat	owned_identity	read=run stat fails; identity=run/root chain changed	identity
BD-PUBLISH	publish	run	find	initially_empty	read=run scan fails; bounds=run contains unexpected entry	identity
BD-PUBLISH	publish	samples,before_record,during_record,after_record	create	private_part	write=part creation fails; identity=part metadata wrong	publish
BD-PUBLISH	publish	samples,before_record,during_record,after_record	copy	staged_bytes	write=complete copy fails	publish
BD-PUBLISH	publish	samples,before_record,during_record,after_record	chmod	published_mode	status=mode application fails	publish
BD-PUBLISH	publish	samples,before_record,during_record,after_record	sync	staged_file	sync=file Sync fails	publish
BD-PUBLISH	publish	samples,before_record,during_record,after_record	rename	publish_leaf	status=atomic publication fails	publish
BD-PUBLISH	publish	run	sync	published_directory	sync=publication directory Sync fails	publish
BD-RETAIN-WRITE	retention	diagnostics	lock	sole_writer	status=nonblocking lock busy/unsupported/unavailable	retain
BD-RETAIN-WRITE	retention	diagnostics	open	same_root	read=held root unavailable; identity=root/file ownership/link metadata changed	identity
BD-RETAIN-WRITE	retention	events	validate	incoming	shape=event invalid or tuple undeclared; bounds=record/count/aggregate cap exceeded	retain
BD-RETAIN-WRITE	retention	events	append	complete_record	write=short/nonprogress/error write; status=helper deadline	retain
BD-RETAIN-SYNC	retention	events	sync	committed_prefix	sync=event file Sync fails	retain
BD-RETAIN-FINAL	retention	terminal	create	private_part	write=part create fails; identity=part type/link/owner/mode differs	retain
BD-RETAIN-FINAL	retention	terminal	write	complete_snapshot	write=short/nonprogress/error write; bounds=snapshot exceeds 16 KiB	retain
BD-RETAIN-SYNC	retention	terminal	sync	staged_file	sync=terminal part Sync fails	retain
BD-RETAIN-FINAL	retention	terminal	rename	snapshot	status=atomic replacement fails	retain
BD-RETAIN-SYNC	retention	diagnostics	sync	directory	sync=directory Sync fails	retain
BD-RETAIN-FINAL	retention	terminal	validate	final_relation	identity=primary/cleanup/status/work/publication relation inconsistent	retain
BC-SEED	seed	store	open	canonical_policy	status=canonical synthetic store open/policy fails	child
BC-SEED	seed	titles	library	memberships	status=canonical title/slot/membership batch fails	child
BC-SEED	seed	episodes	library	population	status=canonical episode/slot-episode batch fails	child
BC-SEED	seed	aliases	library	visibility	status=canonical alias batch fails	child
BC-SEED	seed	history	writer	synthetic_population	status=synthetic history batch fails	child
BC-SEED	seed	releases	writer	synthetic_population	status=synthetic release batch fails	child
BC-SEED	seed	work	bounds	seed_budget	bounds=480-second/2-GiB seed bound exceeded	protocol
BC-SEED	seed	fixture	reconcile	counts	identity=exact population/duplicate/skew counts differ	protocol
BC-SEED	seed	fixture	reconcile	integrity	identity=FK/rollup/search invariant differs	protocol
BC-SEED	seed	fixture	hash	logical_digest	identity=deterministic logical digest differs	protocol
BC-SNAPSHOT	snapshot	store	close	checkpoint	status=canonical close/checkpoint fails	child
BC-SNAPSHOT	snapshot	fixture	copy	closed_snapshot	status=closed copy fails	child
BC-SNAPSHOT	snapshot	fixture	reopen	verified_snapshot	status=reopen fails; identity=verified snapshot differs	protocol
BC-SNAPSHOT	execution	work	reset	execution_copy	status=fresh execution copy fails; identity=reset logical fixture differs	protocol
BC-START	execution	worker	launch	production_binary	status=worker launch fails; identity=executed binary/build identity differs	child
BC-START	execution	composition	start	ready	status=canonical Start refuses/fails; bounds=ready not reached within execution deadline	child
BC-LIST	execution	list_call	invoke	production_query	status=actual List returns error; identity=IDs/total/page oracle differs	child
BC-FTS	execution	search_call	invoke	production_query	status=actual Search returns error; identity=FTS oracle differs	child
BC-ADMIT	execution	prune	accept	new_runnable	status=Accept refuses/fails; identity=coalesced/non-new job or wrong returned identity	child
BC-RUNNING	execution	prune	observe	matching_job	status=event/read fails; identity=running job differs; bounds=matching running event missing by deadline	child
BC-RUNNING	execution	prune	observe	succeeded	status=job fails; bounds=job terminal witness absent by deadline	child
BC-LOAD	execution	store_load	writer	saturation	status=real background writer fails; bounds=required occupancy/commit witness absent	child
BC-LOAD	execution	ingest_load	operation	saturation	status=actual ingest/parse/encoding loop fails; bounds=required occupancy/operation witness absent	child
BC-LOAD	execution	write_control	writer	blocked_admission	status=controlled transaction fails; identity=committed bulk/writer-wait relation wrong; bounds=control exceeds its one-second bound	protocol
BC-RESOURCES	execution	parent_proc	read	rss_bytes	read=parent RSS unavailable; shape=parent RSS unusable	access
BC-RESOURCES	execution	parent_proc	read	hwm_bytes	read=parent HWM unavailable; shape=parent HWM unusable	access
BC-RESOURCES	execution	worker_proc	read	rss_bytes	read=worker RSS unavailable; shape=worker RSS unusable	access
BC-RESOURCES	execution	worker_proc	read	hwm_bytes	read=worker final HWM unavailable; shape=worker HWM unusable	access
BC-RESOURCES	execution	parent_proc,worker_proc	io_start	io_file	read=initial process I/O file open or complete-read fails	access
BC-RESOURCES	execution	parent_proc,worker_proc	io_end	io_file	read=final process I/O file open or complete-read fails	access
BC-RESOURCES	execution	parent_proc,worker_proc	io_start	rchar	missing=required initial rchar absent; shape=initial rchar duplicate, malformed or outside counter range	parser
BC-RESOURCES	execution	parent_proc,worker_proc	io_end	rchar	missing=required final rchar absent; shape=final rchar duplicate, malformed, outside counter range or regressed	parser
BC-RESOURCES	execution	parent_proc,worker_proc	io_start	wchar	missing=required initial wchar absent; shape=initial wchar duplicate, malformed or outside counter range	parser
BC-RESOURCES	execution	parent_proc,worker_proc	io_end	wchar	missing=required final wchar absent; shape=final wchar duplicate, malformed, outside counter range or regressed	parser
BC-RESOURCES	execution	parent_runtime	read	heap_bytes	read=parent Go heap unavailable; shape=parent heap unusable	access
BC-RESOURCES	execution	worker_runtime	read	heap_bytes	read=worker Go heap unavailable; shape=worker heap unusable	access
BC-RESOURCES	execution	allocations	read	delta_counts	read=allocation counters unavailable; shape=counter reset/delta/count unusable	access
BC-RESOURCES	execution	cgroup	read	current_bytes	read=memory.current unavailable; shape=value unusable	access
BC-RESOURCES	execution	cgroup	read	peak_bytes	read=memory.peak unavailable; shape=value unusable	access
BC-RESOURCES	execution	cgroup	read	oom_events	read=memory.events unavailable; shape=required OOM counters unusable	access
BC-RESOURCES	execution	store_probe	read	writer_waits	read=writer/commit/wait samples unavailable; shape=sample/count relation unusable	access
BC-RESOURCES	execution	wal	read	bytes	read=WAL bytes unavailable; shape=value unusable	access
BC-RESOURCES	execution	checkpoint	read	progress	read=checkpoint progress unavailable; shape=progress/count relation unusable	access
BC-RESOURCES	execution	store_policy	read	effective	read=effective connections/policy unavailable; identity=actual policy differs	protocol
BC-STOP	drain	composition	stop	bounded	status=canonical Stop fails; bounds=drain exceeds execution deadline	child
BC-STOP	drain	worker	wait	terminal	status=worker nonzero/unknown terminal; bounds=worker does not terminate within deadline	child
BC-SAMPLES	serialize	samples	validate	inventory	identity=arm/case/cache/position/build/control/count relation incomplete	protocol
BC-SAMPLES	serialize	samples	encode	canonical	write=bounded sample serialization fails; bounds=raw sample cap exceeded	protocol
BC-SAMPLES	serialize	checkpoint	replace	safe_diagnostic	write=checkpoint complete-write fails; sync=checkpoint durability fails	retain`

// retentionPendingTSV is the one base/Wanted row beyond the original 712-leaf
// map: the predecessor retirement of a successful pending successor.
const retentionPendingTSV = `BD-RETAIN-FINAL	retention	terminal	unlink	pending_predecessor	status=exact proven pending predecessor unlink fails after successful exchange and successor directory-Sync	retain`

func parseRetentionRows(text string) ([]retentionRow, error) {
	var rows []retentionRow
	for _, line := range strings.Split(strings.TrimSpace(text), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != 7 {
			return nil, fmt.Errorf("retention row has %d fields", len(f))
		}
		rows = append(rows, retentionRow{f[0], f[1], f[2], f[3], f[4], f[5], f[6]})
	}
	return rows, nil
}

func expandRetention(rows []retentionRow) ([]retentionLeaf, error) {
	var leaves []retentionLeaf
	for _, row := range rows {
		for _, stage := range strings.Split(row.Stages, ",") {
			for _, resource := range strings.Split(row.Resources, ",") {
				for _, item := range strings.Split(row.Checks, ";") {
					check, _, ok := strings.Cut(strings.TrimSpace(item), "=")
					if !ok || check == "" {
						return nil, errors.New("retention check is not check=meaning")
					}
					leaves = append(leaves, retentionLeaf{
						Family: row.Family, Stage: stage, Resource: resource, Emitter: row.Emitter,
						Predicate: row.Predicate, Check: check, Decision: row.Decision,
					})
				}
			}
		}
	}
	return leaves, nil
}

var (
	retentionRows      = mustRetentionRows()
	retentionTable     = mustRetentionLeaves(retentionRows)
	retentionByID      = retentionIndex(retentionTable)
	retentionDecisions = map[string]bool{
		"prepare": true, "access": true, "parser": true, "identity": true, "eligibility": true,
		"protocol": true, "child": true, "transport": true, "terminal": true, "cleanup": true,
		"publish": true, "retain": true,
	}
	retentionFamilies = map[string]bool{
		"preparation": true, "observation": true, "child": true, "timeout": true, "signal": true,
		"export": true, "publication": true, "cleanup": true, "retention": true,
	}
	retentionOutcomes = map[string]bool{
		"failed": true, "unavailable": true, "ineligible": true, "interrupted": true,
	}
	retentionStages = retentionStageSet(retentionTable)
)

func mustRetentionRows() []retentionRow {
	rows, err := parseRetentionRows(retentionMapTSV + "\n" + retentionPendingTSV)
	if err != nil {
		panic(err)
	}
	return rows
}

func mustRetentionLeaves(rows []retentionRow) []retentionLeaf {
	leaves, err := expandRetention(rows)
	if err != nil {
		panic(err)
	}
	if len(leaves) != retainTotalLeaves {
		panic(fmt.Sprintf("retention expansion = %d leaves, want %d", len(leaves), retainTotalLeaves))
	}
	if countPrefix(leaves, "BD-") != retainHostLeaves || countPrefix(leaves, "BC-") != retainChildLeaves {
		panic("retention host/child split drifted")
	}
	return leaves
}

func countPrefix(leaves []retentionLeaf, prefix string) int {
	n := 0
	for _, l := range leaves {
		if strings.HasPrefix(l.Family, prefix) {
			n++
		}
	}
	return n
}

func retentionIndex(leaves []retentionLeaf) map[string]retentionLeaf {
	m := make(map[string]retentionLeaf, len(leaves))
	for _, l := range leaves {
		id := l.ID()
		if _, dup := m[id]; dup {
			panic("duplicate retention ID " + id)
		}
		m[id] = l
	}
	return m
}

func retentionStageSet(leaves []retentionLeaf) map[string]bool {
	m := make(map[string]bool)
	for _, l := range leaves {
		m[l.Stage] = true
	}
	return m
}

// lookupRetention returns the one legal leaf for id and refuses any
// disagreement between the ID and its six components.
func lookupRetention(id string) (retentionLeaf, bool) {
	if len(id) == 0 || len(id) > retainMaxName {
		return retentionLeaf{}, false
	}
	parts := strings.Split(id, ":")
	if len(parts) != 6 {
		return retentionLeaf{}, false
	}
	l, ok := retentionByID[id]
	if !ok {
		return retentionLeaf{}, false
	}
	if l.Family != parts[0] || l.Stage != parts[1] || l.Resource != parts[2] ||
		l.Emitter != parts[3] || l.Predicate != parts[4] || l.Check != parts[5] {
		return retentionLeaf{}, false
	}
	return l, true
}

func validRetainToken(s string, max int) bool {
	if len(s) == 0 || len(s) > max {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' {
			continue
		}
		return false
	}
	return s[0] >= 'a' && s[0] <= 'z'
}

func validRetainReason(s string) bool { return validRetainToken(s, 64) }

// safeRetainReason keeps a non-secret lexical reason and replaces anything else
// with the fixed malformed/redacted codes. A selected secret value is never
// retained, even inside an otherwise legal token.
func safeRetainReason(raw string, environ []string) string {
	if !validRetainReason(raw) {
		return "malformed"
	}
	values, ok := selectValues(environ)
	if !ok {
		return "redacted"
	}
	for _, v := range values {
		if len(v) > 0 && bytes.Contains([]byte(raw), v) {
			return "redacted"
		}
	}
	return raw
}

func validRetainRun(s string) bool {
	rest, ok := strings.CutPrefix(s, "bench-")
	if !ok {
		return false
	}
	_, err := time.Parse("20060102T150405Z", rest)
	return err == nil
}

func validLowerHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := range n {
		c := s[i]
		if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' {
			continue
		}
		return false
	}
	return true
}

func validRetainImage(s string) bool {
	rest, ok := strings.CutPrefix(s, "sha256:")
	return ok && validLowerHex(rest, 64)
}

type retainIdentity struct {
	Schema   int64  `json:"schema"`
	Run      string `json:"run"`
	Attempt  string `json:"attempt"`
	Image    string `json:"image"`
	Inputs   string `json:"inputs"`
	Protocol string `json:"protocol"`
	Fixture  string `json:"fixture"`
	Build    string `json:"build"`
}

var (
	retainIdentityKeys = []string{"schema", "run", "attempt", "image", "inputs", "protocol", "fixture", "build"}
	retainEventKeys    = []string{"schema", "attempt", "seq", "boundary_id", "stage", "resource", "emitter", "predicate",
		"check", "family", "outcome", "original_exit", "producer_exit", "sink_exit", "observation", "operation",
		"completed", "reason"}
	retainTerminalKeys = []string{"schema", "attempt", "generation", "state", "primary", "cleanup", "last_stage",
		"last_operation", "child_exit", "artifact_state", "work_state", "published", "event_count"}
)

func (i retainIdentity) valid() error {
	if i.Schema != retainSchema || !validRetainRun(i.Run) || !validLowerHex(i.Attempt, 32) ||
		!validRetainImage(i.Image) || !validLowerHex(i.Inputs, 64) || !validLowerHex(i.Protocol, 64) ||
		!validLowerHex(i.Fixture, 64) || !validLowerHex(i.Build, 64) {
		return errors.New("identity")
	}
	return nil
}

// exitValue is an integer 0..255 or the literal string "unavailable".
type exitValue struct {
	Value       int64
	Unavailable bool
}

func (e exitValue) MarshalJSON() ([]byte, error) {
	if e.Unavailable {
		return []byte(`"unavailable"`), nil
	}
	return json.Marshal(e.Value)
}

func (e *exitValue) UnmarshalJSON(data []byte) error {
	if string(data) == `"unavailable"` {
		e.Value, e.Unavailable = 0, true
		return nil
	}
	var v int64
	if err := json.Unmarshal(data, &v); err != nil || v < 0 || v > 255 {
		return errors.New("exit")
	}
	e.Value, e.Unavailable = v, false
	return nil
}

type retainEvent struct {
	Schema       int64     `json:"schema"`
	Attempt      string    `json:"attempt"`
	Seq          int64     `json:"seq"`
	BoundaryID   string    `json:"boundary_id"`
	Stage        string    `json:"stage"`
	Resource     string    `json:"resource"`
	Emitter      string    `json:"emitter"`
	Predicate    string    `json:"predicate"`
	Check        string    `json:"check"`
	Family       string    `json:"family"`
	Outcome      string    `json:"outcome"`
	OriginalExit int64     `json:"original_exit"`
	ProducerExit exitValue `json:"producer_exit"`
	SinkExit     exitValue `json:"sink_exit"`
	Observation  int64     `json:"observation"`
	Operation    int64     `json:"operation"`
	Completed    int64     `json:"completed"`
	Reason       string    `json:"reason"`
}

func (e retainEvent) valid() error {
	if e.Schema != retainSchema || !validLowerHex(e.Attempt, 32) || e.Seq < 1 || e.Seq > retainMaxEvents {
		return errors.New("event")
	}
	leaf, ok := lookupRetention(e.BoundaryID)
	if !ok || leaf.Stage != e.Stage || leaf.Resource != e.Resource || leaf.Emitter != e.Emitter ||
		leaf.Predicate != e.Predicate || leaf.Check != e.Check {
		return errors.New("event tuple")
	}
	if !retentionFamilies[e.Family] || !retentionOutcomes[e.Outcome] ||
		e.OriginalExit < 0 || e.OriginalExit > 255 ||
		e.Observation < 0 || e.Observation > retainMaxOperation ||
		e.Operation < 0 || e.Operation > retainMaxOperation ||
		e.Completed < 0 || e.Completed > retainMaxOperation ||
		!validRetainReason(e.Reason) {
		return errors.New("event field")
	}
	return nil
}

type retainTerminal struct {
	Schema        int64             `json:"schema"`
	Attempt       string            `json:"attempt"`
	Generation    int64             `json:"generation"`
	State         string            `json:"state"`
	Primary       json.RawMessage   `json:"primary"`
	Cleanup       []json.RawMessage `json:"cleanup"`
	LastStage     string            `json:"last_stage"`
	LastOperation int64             `json:"last_operation"`
	ChildExit     exitValue         `json:"child_exit"`
	ArtifactState string            `json:"artifact_state"`
	WorkState     string            `json:"work_state"`
	Published     bool              `json:"published"`
	EventCount    int64             `json:"event_count"`
}

func (t retainTerminal) valid() error {
	if t.Schema != retainSchema || !validLowerHex(t.Attempt, 32) || t.Generation < 0 ||
		t.Generation > retainMaxGeneration || !retentionStages[t.LastStage] ||
		t.LastOperation < 0 || t.LastOperation > retainMaxOperation ||
		t.EventCount < 0 || t.EventCount > retainMaxEvents {
		return errors.New("terminal")
	}
	switch t.State {
	case "in_flight", "failed", "interrupted", "complete":
	default:
		return errors.New("terminal state")
	}
	if t.ArtifactState != "durable" && t.ArtifactState != "incomplete" {
		return errors.New("artifact state")
	}
	if t.WorkState != "not_created" && t.WorkState != "private_retained" && t.WorkState != "removed_after_success" {
		return errors.New("work state")
	}
	if len(t.Cleanup) > 64 {
		return errors.New("cleanup")
	}
	if t.State == "complete" {
		if string(t.Primary) != `"none"` || t.ChildExit.Unavailable || t.ChildExit.Value != 0 ||
			!t.Published || t.WorkState != "removed_after_success" || t.ArtifactState != "durable" {
			return errors.New("complete relation")
		}
	}
	return nil
}

// decodeStrictObject checks one JSON object's exact key set, no duplicate key,
// no null value and no trailing token, and returns its raw members.
func decodeStrictObject(data []byte, keys []string) (map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, errors.New("object")
	}
	seen := make(map[string]json.RawMessage, len(keys))
	for dec.More() {
		kt, err := dec.Token()
		if err != nil {
			return nil, err
		}
		k, ok := kt.(string)
		if !ok {
			return nil, errors.New("key")
		}
		if _, dup := seen[k]; dup {
			return nil, errors.New("duplicate key")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, err
		}
		seen[k] = raw
	}
	if tok, err = dec.Token(); err != nil || tok != json.Delim('}') {
		return nil, errors.New("object close")
	}
	if _, err = dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing")
	}
	if len(seen) != len(keys) {
		return nil, errors.New("key set")
	}
	for _, k := range keys {
		raw, ok := seen[k]
		if !ok {
			return nil, errors.New("missing key")
		}
		if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return nil, errors.New("null")
		}
	}
	return seen, nil
}

func decodeIdentity(data []byte) (retainIdentity, error) {
	var v retainIdentity
	if _, err := decodeStrictObject(data, retainIdentityKeys); err != nil {
		return v, err
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return v, err
	}
	if err := v.valid(); err != nil {
		return v, err
	}
	return v, nil
}

func decodeEvent(data []byte) (retainEvent, error) {
	var v retainEvent
	if _, err := decodeStrictObject(data, retainEventKeys); err != nil {
		return v, err
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return v, err
	}
	if err := v.valid(); err != nil {
		return v, err
	}
	return v, nil
}

func decodeTerminal(data []byte) (retainTerminal, error) {
	var v retainTerminal
	if _, err := decodeStrictObject(data, retainTerminalKeys); err != nil {
		return v, err
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return v, err
	}
	if err := v.valid(); err != nil {
		return v, err
	}
	if string(v.Primary) != `"none"` {
		e, err := decodeEvent(v.Primary)
		if err != nil {
			return v, err
		}
		if e.Attempt != v.Attempt {
			return v, errors.New("primary attempt")
		}
	}
	for _, raw := range v.Cleanup {
		e, err := decodeEvent(raw)
		if err != nil {
			return v, err
		}
		if e.Attempt != v.Attempt {
			return v, errors.New("cleanup attempt")
		}
	}
	return v, nil
}

// retainLeafError names the one boundary leaf a writer operation reached.
// Retention cannot persist a report of its own persistence failure, so the
// caller prints only this fixed ID.
type retainLeafError struct {
	id  string
	err error
}

func (e retainLeafError) Error() string { return e.id + ": " + e.err.Error() }
func (e retainLeafError) Unwrap() error { return e.err }

func retainLeaf(id string, err error) error {
	if err == nil {
		return nil
	}
	return retainLeafError{id: id, err: err}
}

func retainReachedLeaf(err error) string {
	var leaf retainLeafError
	if errors.As(err, &leaf) {
		return leaf.id
	}
	return ""
}

// retainOps is the writer's durability seam. Production wires the real file
// and directory operations; the delegated Sync/Rename leaves are reached by
// passing a failing operation from the test, never by a production flag.
type retainOps struct {
	write    func(*os.File, []byte) (int, error)
	sync     func(*os.File) error
	renameAt func(int, string, int, string) error
	exchange func(int, string, int, string) error
	unlinkAt func(int, string) error
	verify   func(string, syscall.Stat_t, os.FileMode) error
}

var (
	errRetainLock     = errors.New("lock")
	errRetainRoot     = errors.New("root")
	errRetainIdentity = errors.New("identity")
	errRetainCap      = errors.New("cap")
	errRetainTorn     = errors.New("partial event suffix")
	errRetainDeadline = errors.New("helper deadline")
)

func realRetainOps() retainOps {
	return retainOps{
		write:    func(f *os.File, p []byte) (int, error) { return f.Write(p) },
		sync:     func(f *os.File) error { return f.Sync() },
		renameAt: func(od int, op string, nd int, np string) error { return syscall.Renameat(od, op, nd, np) },
		exchange: func(od int, op string, nd int, np string) error { return renameExchangeAt(od, op, nd, np) },
		unlinkAt: func(dirfd int, name string) error { return syscall.Unlinkat(dirfd, name) },
	}
}

// The host-redact stage builds this helper with no go.sum and only the standard
// library, so the atomic exchange is issued directly. The dev image builds the
// helper for linux/amd64 only (deploy/dev/Dockerfile); these are its
// SYS_renameat2 trap and RENAME_EXCHANGE flag. Any other architecture fails
// closed before the protected effect rather than issuing a foreign trap.
const (
	sysRenameat2   = 316
	renameExchange = 2
)

func renameExchangeAt(od int, op string, nd int, np string) error {
	if runtime.GOARCH != "amd64" {
		return syscall.ENOSYS
	}
	oldPath, err := syscall.BytePtrFromString(op)
	if err != nil {
		return err
	}
	newPath, err := syscall.BytePtrFromString(np)
	if err != nil {
		return err
	}
	_, _, errno := syscall.Syscall6(sysRenameat2, uintptr(od), uintptr(unsafe.Pointer(oldPath)),
		uintptr(nd), uintptr(unsafe.Pointer(newPath)), renameExchange, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

// retainLeaves names the create, write, identity, sync, rename and directory-sync
// leaves of one file mutation. A create leaf names the part-file open; write the
// complete-write; bounds a size cap.
type retainLeaves struct {
	create   string
	write    string
	bounds   string
	identity string
	sync     string
	rename   string
	unlink   string
	dirSync  string
}

// retainStore is one held diagnostic-directory descriptor. Every mutation is
// serialized by the nonblocking lock on that descriptor.
type retainStore struct {
	dir string
	f   *os.File
	ops retainOps
}

func openRetainStore(dir string, ops retainOps) (*retainStore, error) {
	if dir == "" {
		return nil, errors.New("dir")
	}
	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = syscall.Close(fd) // the caller gets the lock failure; this descriptor is abandoned here
		return nil, errRetainLock
	}
	f := os.NewFile(uintptr(fd), dir)
	fi, err := f.Stat()
	if err != nil {
		_ = f.Close() // the stat error is the result; this descriptor is abandoned here
		return nil, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() || fi.Mode().Perm() != 0700 || !fi.IsDir() {
		_ = f.Close() // the identity refusal is the result; this descriptor is abandoned here
		return nil, errRetainRoot
	}
	return &retainStore{dir: dir, f: f, ops: ops}, nil
}

func (s *retainStore) close() { _ = s.f.Close() }

// retainOpenLeaf names the reachable leaf of a failed store open: a busy or
// unsupported lock is the sole-writer leaf, a failed open is its read leaf and
// a changed root is its identity leaf.
func retainOpenLeaf(err error) string {
	switch {
	case errors.Is(err, errRetainLock):
		return "BD-RETAIN-WRITE:retention:diagnostics:lock:sole_writer:status"
	case errors.Is(err, errRetainRoot):
		return "BD-RETAIN-WRITE:retention:diagnostics:open:same_root:identity"
	default:
		return "BD-RETAIN-WRITE:retention:diagnostics:open:same_root:read"
	}
}

// retainInitOpenLeaf: the bootstrap open creates the artifact, so every failure
// there is the artifact's own rooted-owner identity leaf.
const retainInitOpenLeaf = "BD-ARTIFACT:prepare:diagnostics:open:rooted_owner:identity"

// retainRootLeaf names the reachable leaf of a failed held-root read: an
// unavailable read is the read leaf, while a substituted file's ownership,
// link count or mode is the same-root identity leaf.
func retainRootLeaf(err error) string {
	if errors.Is(err, errRetainIdentity) {
		return "BD-RETAIN-WRITE:retention:diagnostics:open:same_root:identity"
	}
	return "BD-RETAIN-WRITE:retention:diagnostics:open:same_root:read"
}

// statFile reads the name relative to the held root, never by walking the
// directory again: a renamed or substituted root cannot redirect a write.
func (s *retainStore) statFile(name string) (syscall.Stat_t, error) {
	var st syscall.Stat_t
	fd, err := syscall.Openat(int(s.f.Fd()), name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return st, err
	}
	defer func() { _ = syscall.Close(fd) }() // closing the read-only descriptor cannot change the stat result
	if err := syscall.Fstat(fd, &st); err != nil {
		return st, err
	}
	return st, nil
}

func (s *retainStore) write(f *os.File, p []byte) (int, error) {
	if s.ops.write != nil {
		return s.ops.write(f, p)
	}
	return f.Write(p)
}

func (s *retainStore) checkFile(name string, wantPerm os.FileMode) error {
	st, err := s.statFile(name)
	if err != nil {
		return err
	}
	if s.ops.verify != nil {
		return s.ops.verify(name, st, wantPerm)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Nlink != 1 || int(st.Uid) != os.Geteuid() ||
		os.FileMode(st.Mode&0777) != wantPerm {
		return errRetainIdentity
	}
	return nil
}

func (s *retainStore) openFile(name string, flag int) (*os.File, error) {
	fd, err := syscall.Openat(int(s.f.Fd()), name, flag|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	if err := syscall.Fchmod(fd, 0600); err != nil {
		_ = f.Close() // the chmod failure is the result; this descriptor is abandoned here
		return nil, err
	}
	return f, nil
}

func (s *retainStore) read(name string, max int) ([]byte, error) {
	if err := s.checkFile(name, 0600); err != nil {
		return nil, err
	}
	f, err := s.openFile(name, syscall.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }() // closing the read-only descriptor cannot change the read result
	data, err := io.ReadAll(io.LimitReader(f, int64(max)+1))
	if err != nil {
		return nil, err
	}
	if len(data) > max {
		return nil, errRetainCap
	}
	return data, nil
}

func (s *retainStore) create(name string, data []byte, l retainLeaves) error {
	f, err := s.openFile(name, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL)
	if err != nil {
		if l.create != "" {
			return retainLeaf(l.create, err)
		}
		return retainLeaf(l.write, err)
	}
	_, werr := s.write(f, data)
	if werr == nil {
		werr = s.ops.sync(f)
		if werr != nil {
			werr = retainLeaf(l.sync, werr)
		}
	} else {
		werr = retainLeaf(l.write, werr)
	}
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return retainLeaf(l.sync, cerr)
	}
	return retainLeaf(l.identity, s.checkFile(name, 0600))
}

func (s *retainStore) replace(name string, data []byte, l retainLeaves) error {
	if len(data) > retainMaxTerminal {
		bounds := l.bounds
		if bounds == "" {
			bounds = l.write
		}
		return retainLeaf(bounds, errRetainCap)
	}
	part := name + ".part"
	_ = syscall.Unlinkat(int(s.f.Fd()), part)
	partLeaves := retainLeaves{create: l.create, write: l.write, identity: l.identity, sync: l.sync}
	if err := s.create(part, data, partLeaves); err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			_ = syscall.Unlinkat(int(s.f.Fd()), part)
		}
	}()
	if err := s.ops.renameAt(int(s.f.Fd()), part, int(s.f.Fd()), name); err != nil {
		return retainLeaf(l.rename, err)
	}
	if err := s.checkFile(name, 0600); err != nil {
		return retainLeaf(l.rename, err)
	}
	if err := s.ops.sync(s.f); err != nil {
		return retainLeaf(l.dirSync, err)
	}
	cleanup = false
	return nil
}

// exchangeTerminal stages the successor in the absent part, exchanges it with
// the held terminal, and directory-Syncs the result. The held terminal is then
// re-read: only the exact staged successor may survive the exchange. A pending
// successor proves the predecessor left in part is byte-identical to the
// pre-exchange terminal, unlinks it and Syncs the retirement; a final successor
// keeps that predecessor in part. Every failure after the exchange preserves
// both surviving bodies.
func (s *retainStore) exchangeTerminal(name string, data []byte, pending bool, oldRaw []byte, l retainLeaves) error {
	if len(data) > retainMaxTerminal {
		bounds := l.bounds
		if bounds == "" {
			bounds = l.write
		}
		return retainLeaf(bounds, errRetainCap)
	}
	part := name + ".part"
	if err := s.create(part, data, retainLeaves{create: l.create, write: l.write,
		identity: l.identity, sync: l.sync}); err != nil {
		return err
	}
	if err := s.ops.exchange(int(s.f.Fd()), part, int(s.f.Fd()), name); err != nil {
		return retainLeaf(l.rename, err)
	}
	if err := s.checkFile(name, 0600); err != nil {
		return retainLeaf(l.rename, err)
	}
	if err := s.ops.sync(s.f); err != nil {
		return retainLeaf(l.dirSync, err)
	}
	current, err := s.read(name, retainMaxTerminal)
	if err != nil {
		return retainLeaf(l.rename, err)
	}
	if !bytes.Equal(current, data) {
		return retainLeaf(l.rename, errors.New("successor"))
	}
	if !pending {
		return nil
	}
	predecessor, err := s.read(part, retainMaxTerminal)
	if err != nil {
		return retainLeaf(l.unlink, err)
	}
	if !bytes.Equal(predecessor, oldRaw) {
		return retainLeaf(l.unlink, errors.New("predecessor"))
	}
	if err := s.ops.unlinkAt(int(s.f.Fd()), part); err != nil {
		return retainLeaf(l.unlink, err)
	}
	if err := s.ops.sync(s.f); err != nil {
		return retainLeaf(l.dirSync, err)
	}
	return nil
}

func (s *retainStore) identity() (retainIdentity, error) {
	data, err := s.read("identity.json", retainMaxIdentity)
	if err != nil {
		return retainIdentity{}, err
	}
	return decodeIdentity(data)
}

func (s *retainStore) terminal() (retainTerminal, []byte, error) {
	data, err := s.read("terminal.json", retainMaxTerminal)
	if err != nil {
		return retainTerminal{}, nil, err
	}
	t, err := decodeTerminal(data)
	return t, data, err
}

// events reads the committed prefix. A torn final line is not a committed
// event: it is dropped and reported, so the reader can classify the artifact
// incomplete instead of silently accepting or repairing the journal.
func (s *retainStore) events() ([]retainEvent, bool, error) {
	data, err := s.read("events.jsonl", retainMaxEventsBytes)
	if err != nil {
		return nil, false, err
	}
	if len(data) == 0 {
		return nil, false, nil
	}
	incomplete := false
	if data[len(data)-1] != '\n' {
		incomplete = true
		if i := bytes.LastIndexByte(data, '\n'); i >= 0 {
			data = data[:i+1]
		} else {
			data = nil
		}
	}
	lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
	events := make([]retainEvent, 0, len(lines))
	for _, line := range lines {
		if len(line) == 0 {
			return nil, false, errors.New("event record")
		}
		if len(line)+1 > retainMaxRecord {
			return nil, false, errRetainCap
		}
		e, err := decodeEvent(line)
		if err != nil {
			return nil, false, err
		}
		if e.Seq != int64(len(events)+1) {
			return nil, false, errors.New("event seq")
		}
		events = append(events, e)
	}
	return events, incomplete, nil
}

func (s *retainStore) appendEvent(e retainEvent) error {
	const validateShape = "BD-RETAIN-WRITE:retention:events:validate:incoming:shape"
	const validateBounds = "BD-RETAIN-WRITE:retention:events:validate:incoming:bounds"
	const appendWrite = "BD-RETAIN-WRITE:retention:events:append:complete_record:write"
	const appendStatus = "BD-RETAIN-WRITE:retention:events:append:complete_record:status"
	const eventsSync = "BD-RETAIN-SYNC:retention:events:sync:committed_prefix:sync"
	events, incomplete, err := s.events()
	if err != nil {
		if errors.Is(err, errRetainCap) {
			return retainLeaf(validateBounds, err)
		}
		if errors.Is(err, errRetainIdentity) {
			return retainLeaf(retainRootLeaf(err), err)
		}
		return retainLeaf(validateShape, err)
	}
	if incomplete {
		// A torn suffix is never repaired in place and never appended after.
		return retainLeaf(appendWrite, errRetainTorn)
	}
	e.Seq = int64(len(events) + 1)
	if len(events) >= retainMaxEvents {
		return retainLeaf(validateBounds, errRetainCap)
	}
	data, err := json.Marshal(e)
	if err != nil {
		return retainLeaf(validateShape, err)
	}
	line := append(data, '\n')
	if len(data)+1 > retainMaxRecord {
		return retainLeaf(validateBounds, errRetainCap)
	}
	if err := e.valid(); err != nil {
		return retainLeaf(validateShape, err)
	}
	info, err := s.statFile("events.jsonl")
	if err != nil {
		return retainLeaf(appendWrite, err)
	}
	if info.Size+int64(len(line)) > retainMaxEventsBytes {
		return retainLeaf(validateBounds, errRetainCap)
	}
	if err := s.checkFile("events.jsonl", 0600); err != nil {
		return retainLeaf(appendWrite, err)
	}
	f, err := s.openFile("events.jsonl", syscall.O_WRONLY|syscall.O_APPEND)
	if err != nil {
		return retainLeaf(appendWrite, err)
	}
	_, werr := s.write(f, line)
	if werr != nil {
		// The helper's own deadline is the declared status leaf; any other
		// incomplete write is the record's write leaf.
		if errors.Is(werr, errRetainDeadline) {
			werr = retainLeaf(appendStatus, werr)
		} else {
			werr = retainLeaf(appendWrite, werr)
		}
	} else {
		werr = s.ops.sync(f)
		if werr != nil {
			werr = retainLeaf(eventsSync, werr)
		}
	}
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	if cerr != nil {
		return retainLeaf(eventsSync, cerr)
	}
	return nil
}

func initRetention(dir string, id retainIdentity, ops retainOps) error {
	const identityWrite = "BD-ARTIFACT:prepare:diagnostics:initialize:identity:write"
	const identitySync = "BD-ARTIFACT:prepare:diagnostics:initialize:identity:sync"
	const terminalWrite = "BD-ARTIFACT:prepare:diagnostics:initialize:terminal:write"
	const terminalSync = "BD-ARTIFACT:prepare:diagnostics:initialize:terminal:sync"
	const partCreate = "BD-RETAIN-FINAL:retention:terminal:create:private_part:write"
	const partIdentity = "BD-RETAIN-FINAL:retention:terminal:create:private_part:identity"
	if err := id.valid(); err != nil {
		return retainLeaf(identityWrite, err)
	}
	s, err := openRetainStore(dir, ops)
	if err != nil {
		return retainLeaf(retainInitOpenLeaf, err)
	}
	defer s.close()
	if err := s.create("identity.json", encodeJSON(id), retainLeaves{
		create: identityWrite, write: identityWrite, identity: identityWrite, sync: identitySync}); err != nil {
		return err
	}
	if err := s.create("events.jsonl", nil, retainLeaves{
		create: identityWrite, write: identityWrite, identity: identityWrite, sync: identitySync}); err != nil {
		return err
	}
	t := retainTerminal{
		Schema: retainSchema, Attempt: id.Attempt, Generation: 0, State: "in_flight",
		Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{}, LastStage: "prepare",
		ChildExit: exitValue{Unavailable: true}, ArtifactState: "durable", WorkState: "not_created",
	}
	return s.replace("terminal.json", encodeJSON(t), retainLeaves{
		create: partCreate, write: terminalWrite, identity: partIdentity, sync: terminalSync,
		rename: terminalWrite, dirSync: identitySync})
}

func appendRetention(dir string, e retainEvent, environ []string, ops retainOps) error {
	s, err := openRetainStore(dir, ops)
	if err != nil {
		return retainLeaf(retainOpenLeaf(err), err)
	}
	defer s.close()
	return appendRetained(s, e, environ, "")
}

// appendRetained appends through the already validated held root. A checked
// attempt pins the identity the caller validated: an identity swapped under
// the held root is refused, never adopted as the event's acquisition.
func appendRetained(s *retainStore, e retainEvent, environ []string, checkedAttempt string) error {
	id, err := s.identity()
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	if checkedAttempt != "" && id.Attempt != checkedAttempt {
		return retainLeaf(retainRootLeaf(errRetainIdentity), errRetainIdentity)
	}
	if _, _, err := s.terminal(); err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	e.Attempt = id.Attempt
	e.Reason = safeRetainReason(e.Reason, environ)
	return s.appendEvent(e)
}

func finalizeRetention(dir string, t retainTerminal, ops retainOps) error {
	const finalCreate = "BD-RETAIN-FINAL:retention:terminal:create:private_part:write"
	const finalIdentity = "BD-RETAIN-FINAL:retention:terminal:create:private_part:identity"
	const finalWrite = "BD-RETAIN-FINAL:retention:terminal:write:complete_snapshot:write"
	const finalBounds = "BD-RETAIN-FINAL:retention:terminal:write:complete_snapshot:bounds"
	const finalSync = "BD-RETAIN-SYNC:retention:terminal:sync:staged_file:sync"
	const finalRename = "BD-RETAIN-FINAL:retention:terminal:rename:snapshot:status"
	const finalUnlink = "BD-RETAIN-FINAL:retention:terminal:unlink:pending_predecessor:status"
	const finalDirSync = "BD-RETAIN-SYNC:retention:diagnostics:sync:directory:sync"
	const finalRelation = "BD-RETAIN-FINAL:retention:terminal:validate:final_relation:identity"
	s, err := openRetainStore(dir, ops)
	if err != nil {
		return retainLeaf(retainOpenLeaf(err), err)
	}
	defer s.close()
	id, err := s.identity()
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	old, oldRaw, err := s.terminal()
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	if t.Generation != old.Generation+1 {
		return retainLeaf(finalRelation, errors.New("generation"))
	}
	if t.Attempt != "" && t.Attempt != id.Attempt {
		return retainLeaf(finalRelation, errors.New("attempt"))
	}
	t.Attempt = id.Attempt
	if old.State != "in_flight" {
		return retainLeaf(finalRelation, errors.New("terminal immutable"))
	}
	events, incomplete, err := s.events()
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	if t.EventCount != int64(len(events)) {
		return retainLeaf(finalRelation, errors.New("event count"))
	}
	if incomplete {
		t.ArtifactState = "incomplete"
	}
	resolve := func(raw json.RawMessage) (json.RawMessage, error) {
		if string(raw) == `"none"` {
			return raw, nil
		}
		var ref struct {
			BoundaryID string `json:"boundary_id"`
		}
		if err := json.Unmarshal(raw, &ref); err != nil || ref.BoundaryID == "" {
			return nil, errors.New("relation")
		}
		for _, have := range events {
			if have.BoundaryID == ref.BoundaryID {
				canonical, err := json.Marshal(have)
				if err != nil {
					return nil, err
				}
				return canonical, nil
			}
		}
		return nil, errors.New("relation")
	}
	primary, err := resolve(t.Primary)
	if err != nil {
		return retainLeaf(finalRelation, err)
	}
	t.Primary = primary
	if string(old.Primary) != `"none"` && !bytes.Equal(old.Primary, t.Primary) {
		return retainLeaf(finalRelation, errors.New("primary immutable"))
	}
	for i, raw := range t.Cleanup {
		resolved, err := resolve(raw)
		if err != nil {
			return retainLeaf(finalRelation, err)
		}
		t.Cleanup[i] = resolved
	}
	if t.State == "in_flight" {
		held := make(map[string]bool, len(t.Cleanup))
		for _, raw := range t.Cleanup {
			held[string(raw)] = true
		}
		for _, raw := range old.Cleanup {
			if !held[string(raw)] {
				return retainLeaf(finalRelation, errors.New("cleanup immutable"))
			}
		}
	}
	if err := t.valid(); err != nil {
		return retainLeaf(finalRelation, err)
	}
	return s.exchangeTerminal("terminal.json", encodeJSON(t), t.State == "in_flight", oldRaw, retainLeaves{
		create: finalCreate, write: finalWrite, bounds: finalBounds, identity: finalIdentity, sync: finalSync,
		rename: finalRename, unlink: finalUnlink, dirSync: finalDirSync})
}

func encodeJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

// retainDiagnostic is the child's fixed envelope. The host validates it against
// the artifact's own identity; nothing child-controlled becomes a host ID.
type retainDiagnostic struct {
	Schema    int64           `json:"schema"`
	Attempt   string          `json:"attempt"`
	Run       string          `json:"run"`
	Image     string          `json:"image"`
	Inputs    string          `json:"inputs"`
	Protocol  string          `json:"protocol"`
	Fixture   string          `json:"fixture"`
	Build     string          `json:"build"`
	State     string          `json:"state"`
	Stage     string          `json:"stage"`
	Operation int64           `json:"operation"`
	Completed int64           `json:"completed"`
	ChildExit exitValue       `json:"child_exit"`
	Failure   json.RawMessage `json:"failure"`
}

var retainDiagnosticKeys = []string{"schema", "attempt", "run", "image", "inputs", "protocol", "fixture", "build",
	"state", "stage", "operation", "completed", "child_exit", "failure"}

// acceptDiagnostic validates one transferred child envelope and appends the
// declared legal child leaf as this artifact's primary event. A malformed
// envelope is shape; a complete envelope for another acquisition is identity.
func acceptDiagnostic(dir string, data []byte, childExit int64, environ []string, ops retainOps) (string, string) {
	var d retainDiagnostic
	if _, err := decodeStrictObject(data, retainDiagnosticKeys); err != nil {
		return "", "shape"
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return "", "shape"
	}
	if d.Schema != retainSchema || !validRetainRun(d.Run) || !validLowerHex(d.Attempt, 32) ||
		!validRetainImage(d.Image) || !validLowerHex(d.Inputs, 64) || !validLowerHex(d.Protocol, 64) ||
		!validLowerHex(d.Fixture, 64) || !validLowerHex(d.Build, 64) ||
		!retentionStages[d.Stage] || d.Operation < 0 || d.Operation > retainMaxOperation ||
		d.Completed < 0 || d.Completed > retainMaxOperation || len(d.Failure) == 0 {
		return "", "shape"
	}
	switch d.State {
	case "in_flight", "failed", "complete":
	default:
		return "", "shape"
	}
	s, err := openRetainStore(dir, ops)
	if err != nil {
		return "", retainOpenLeaf(err)
	}
	defer s.close()
	id, err := s.identity()
	if err != nil {
		return "", "identity"
	}
	if d.Attempt != id.Attempt || d.Run != id.Run || d.Image != id.Image || d.Inputs != id.Inputs ||
		d.Protocol != id.Protocol || d.Fixture != id.Fixture || d.Build != id.Build {
		return "", "identity"
	}
	if string(d.Failure) == `"none"` {
		return "none", ""
	}
	var f struct {
		BoundaryID string `json:"boundary_id"`
		Stage      string `json:"stage"`
		Resource   string `json:"resource"`
		Emitter    string `json:"emitter"`
		Predicate  string `json:"predicate"`
		Check      string `json:"check"`
		Reason     string `json:"reason"`
	}
	if _, err := decodeStrictObject(d.Failure, []string{"boundary_id", "stage", "resource", "emitter",
		"predicate", "check", "reason"}); err != nil {
		return "", "shape"
	}
	if err := json.Unmarshal(d.Failure, &f); err != nil {
		return "", "shape"
	}
	leaf, ok := lookupRetention(f.BoundaryID)
	if !ok || !strings.HasPrefix(f.BoundaryID, "BC-") || !validRetainReason(f.Reason) {
		return "", "shape"
	}
	if f.Stage != leaf.Stage || f.Resource != leaf.Resource || f.Emitter != leaf.Emitter ||
		f.Predicate != leaf.Predicate || f.Check != leaf.Check {
		return "", "identity"
	}
	e := retainEvent{Schema: retainSchema, BoundaryID: leaf.ID(), Stage: leaf.Stage, Resource: leaf.Resource,
		Emitter: leaf.Emitter, Predicate: leaf.Predicate, Check: leaf.Check, Family: "child",
		Outcome: "failed", OriginalExit: childExit, ProducerExit: exitValue{Unavailable: true},
		SinkExit: exitValue{Unavailable: true}, Operation: d.Operation, Completed: d.Completed, Reason: f.Reason}
	if err := appendRetained(s, e, environ, id.Attempt); err != nil {
		if reached := retainReachedLeaf(err); reached != "" {
			return "", reached
		}
		return "", "shape"
	}
	return leaf.ID(), ""
}

// runRetain is the specialized -bench-retain protocol. It refuses an unknown
// action, a missing flag or any tuple the finite map does not contain.
func runRetain(args []string, environ []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "retention: usage") // the exit status is the report
		return exitUsage
	}
	action := args[0]
	ops := realRetainOps()
	switch action {
	case "leaves":
		if len(args) != 1 {
			return exitUsage
		}
		for _, l := range retentionTable {
			_, _ = fmt.Fprintf(stdout, "%s\t%s\n", l.ID(), l.Decision) // the exit status is the report
		}
		return exitOK
	case "check":
		fs := newRetainFlags("check")
		boundary := fs.String("boundary", "", "boundary id")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *boundary == "" {
			return exitUsage
		}
		if _, ok := lookupRetention(*boundary); !ok {
			_, _ = fmt.Fprintln(stderr, "retention: undeclared tuple") // the exit status is the report
			return exitUsage
		}
		return exitOK
	case "init":
		fs := newRetainFlags("init")
		dir := fs.String("dir", "", "diagnostic directory")
		run := fs.String("run", "", "run name")
		attempt := fs.String("attempt", "", "attempt")
		image := fs.String("image", "", "image id")
		inputs := fs.String("inputs", "", "inputs digest")
		protocol := fs.String("protocol", "", "protocol digest")
		fixture := fs.String("fixture", "", "fixture digest")
		build := fs.String("build", "", "build digest")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 {
			return exitUsage
		}
		id := retainIdentity{Schema: retainSchema, Run: *run, Attempt: *attempt, Image: *image,
			Inputs: *inputs, Protocol: *protocol, Fixture: *fixture, Build: *build}
		if err := initRetention(*dir, id, ops); err != nil {
			if leaf := retainReachedLeaf(err); leaf != "" {
				_, _ = fmt.Fprintf(stderr, "retention: %s\n", leaf) // the exit status is the report
			} else {
				_, _ = fmt.Fprintln(stderr, "retention: init failed") // the exit status is the report
			}
			return 1
		}
		return exitOK
	case "event":
		fs := newRetainFlags("event")
		dir := fs.String("dir", "", "diagnostic directory")
		boundary := fs.String("boundary", "", "boundary id")
		family := fs.String("family", "", "family")
		outcome := fs.String("outcome", "", "outcome")
		original := fs.Int64("original-exit", 0, "original exit")
		producer := fs.String("producer-exit", "unavailable", "producer exit")
		sink := fs.String("sink-exit", "unavailable", "sink exit")
		observation := fs.Int64("observation", 0, "observation ordinal")
		operation := fs.Int64("operation", 0, "operation ordinal")
		completed := fs.Int64("completed", 0, "completed ordinal")
		reason := fs.String("reason", "", "safe reason")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 {
			return exitUsage
		}
		leaf, ok := lookupRetention(*boundary)
		if !ok {
			_, _ = fmt.Fprintln(stderr, "retention: undeclared tuple") // the exit status is the report
			return exitUsage
		}
		pe, err := parseExit(*producer)
		if err != nil {
			return exitUsage
		}
		se, err := parseExit(*sink)
		if err != nil {
			return exitUsage
		}
		e := retainEvent{Schema: retainSchema, BoundaryID: leaf.ID(), Stage: leaf.Stage, Resource: leaf.Resource,
			Emitter: leaf.Emitter, Predicate: leaf.Predicate, Check: leaf.Check, Family: *family, Outcome: *outcome,
			OriginalExit: *original, ProducerExit: pe, SinkExit: se, Observation: *observation,
			Operation: *operation, Completed: *completed, Reason: *reason}
		if err := appendRetention(*dir, e, environ, ops); err != nil {
			if leaf := retainReachedLeaf(err); leaf != "" {
				_, _ = fmt.Fprintf(stderr, "retention: %s\n", leaf) // the exit status is the report
			} else {
				_, _ = fmt.Fprintln(stderr, "retention: event failed") // the exit status is the report
			}
			return 1
		}
		return exitOK
	case "diagnostic":
		fs := newRetainFlags("diagnostic")
		dir := fs.String("dir", "", "diagnostic directory")
		childExit := fs.Int64("child-exit", 0, "observed child exit")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *dir == "" || *childExit < 0 || *childExit > 255 {
			return exitUsage
		}
		if stdin == nil {
			stdin = os.Stdin
		}
		data, err := io.ReadAll(io.LimitReader(stdin, 8193))
		if err != nil || len(data) > 8192 {
			_, _ = fmt.Fprintln(stderr, "retention: BD-CHILD-DIAG:diagnostic:child_envelope:validate:canonical:shape") // the exit status is the report
			return 1
		}
		leafID, terr := acceptDiagnostic(*dir, data, *childExit, environ, ops)
		if terr != "" {
			if strings.Contains(terr, ":") {
				_, _ = fmt.Fprintf(stderr, "retention: %s\n", terr) // the exit status is the report
			} else {
				_, _ = fmt.Fprintf(stderr, "retention: BD-CHILD-DIAG:diagnostic:child_envelope:validate:canonical:%s\n", terr) // the exit status is the report
			}
			return 1
		}
		_, _ = fmt.Fprintln(stdout, leafID) // the exit status is the report
		return exitOK
	case "terminal":
		fs := newRetainFlags("terminal")
		dir := fs.String("dir", "", "diagnostic directory")
		state := fs.String("state", "", "terminal state")
		generation := fs.Int64("generation", -1, "generation")
		primary := fs.String("primary", "none", "primary boundary id or none")
		cleanup := fs.String("cleanup", "", "comma-separated cleanup boundary ids")
		lastStage := fs.String("last-stage", "", "last stage")
		lastOperation := fs.Int64("last-operation", 0, "last operation")
		child := fs.String("child-exit", "unavailable", "child exit")
		artifact := fs.String("artifact-state", "", "artifact state")
		work := fs.String("work-state", "", "work state")
		published := fs.Bool("published", false, "published")
		eventCount := fs.Int64("event-count", 0, "event count")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *generation < 0 {
			return exitUsage
		}
		childExit, err := parseExit(*child)
		if err != nil {
			return exitUsage
		}
		t := retainTerminal{Schema: retainSchema, Generation: *generation, State: *state,
			Primary: json.RawMessage(`"none"`), Cleanup: []json.RawMessage{}, LastStage: *lastStage,
			LastOperation: *lastOperation, ChildExit: childExit, ArtifactState: *artifact,
			WorkState: *work, Published: *published, EventCount: *eventCount}
		if *primary != "none" {
			if _, ok := lookupRetention(*primary); !ok {
				return exitUsage
			}
			t.Primary = mapPrimary(*primary)
		}
		if *cleanup != "" {
			for _, id := range strings.Split(*cleanup, ",") {
				if _, ok := lookupRetention(id); !ok {
					return exitUsage
				}
				t.Cleanup = append(t.Cleanup, mapPrimary(id))
			}
		}
		if err := finalizeRetention(*dir, t, ops); err != nil {
			if leaf := retainReachedLeaf(err); leaf != "" {
				_, _ = fmt.Fprintf(stderr, "retention: %s\n", leaf) // the exit status is the report
			} else {
				_, _ = fmt.Fprintln(stderr, "retention: terminal failed") // the exit status is the report
			}
			return 1
		}
		return exitOK
	default:
		_, _ = fmt.Fprintln(stderr, "retention: usage") // the exit status is the report
		return exitUsage
	}
}

// mapPrimary is a placeholder event object; finalizeRetention replaces it with
// the exact durable event that the ID names, so a caller cannot invent fields.
func mapPrimary(id string) json.RawMessage {
	return json.RawMessage(`{"boundary_id":"` + id + `"}`)
}

func newRetainFlags(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("redact -bench-retain "+name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	return fs
}

func parseExit(s string) (exitValue, error) {
	if s == "unavailable" {
		return exitValue{Unavailable: true}, nil
	}
	var v int64
	if _, err := fmt.Sscan(s, &v); err != nil || v < 0 || v > 255 || fmt.Sprint(v) != s {
		return exitValue{}, errors.New("exit")
	}
	return exitValue{Value: v}, nil
}
