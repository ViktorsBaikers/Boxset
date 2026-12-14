// Retained diagnostics for one protected synthetic acquisition. The finite map
// and every artifact schema are normative in references/closure-contracts.md;
// this file is the one executable validator and encoder of both. The shell
// lifecycle is a producer and may not supply an arbitrary boundary string.
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"
)

const (
	retainSchema          = 1
	retainHostLeaves      = 618
	retainChildLeaves     = 95
	retainTotalLeaves     = 713
	retainLibraryLeaves   = 30
	retainWantedLeaves    = 45
	retainVersionLeaves   = 8
	retainAnimeLeaves     = 18
	retainMaxRecord       = 2048
	retainMaxEvents       = 256
	retainMaxEventsBytes  = 262144
	retainMaxIdentity     = 8192
	retainMaxTerminal     = 16384
	retainMaxGeneration   = 10000000
	retainMaxOperation    = 10000000
	retainMaxName         = 128
	retainMaxSourceResult = 256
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

// retentionLibraryTSV is the finite Library native-provider table: the
// thirty BC-LR leaves the read-only native stage reader emits, each with its
// table-fixed offline decision. Registration here is their only membership.
const retentionLibraryTSV = `BC-LR	prepare	native_cli	library_cli	contract	parse=malformed or unknown flag or flag-value parse fails	parser
BC-LR	prepare	native_cli	library_cli	contract	conflict=duplicate or mixed mode or positional or output option rejected	parser
BC-LR	prepare	native_cli	library_cli	contract	case=parsed case outside the fixed Q01..Q12 vocabulary	parser
BC-LR	prepare	native_cli	library_cli	contract	visit=parsed visit zero or overflow or noncanonical positive uint32 rejected	parser
BC-LR	prepare	native_inputs	library_reader	contract	read=actual first-record read fails	access
BC-LR	prepare	native_inputs	library_reader	contract	framing=absent or partial first LF record rejected	parser
BC-LR	prepare	native_inputs	library_reader	contract	shape=canonical LibraryInputs decoder rejects the input fields	parser
BC-LR	prepare	native_stdin	library_reader	bounded	bytes=total stdin exceeds its byte cap	protocol
BC-LR	prepare	native_inputs	library_reader	inventory	case=legal CLI case absent from the frozen inputs inventory	identity
BC-LR	prepare	native_inputs	library_reader	inventory	visit=visit outside the selected frozen case inventory	identity
BC-LR	prepare	native_identity	library_reader	binding	read=fixed authoritative identity reader fails	access
BC-LR	prepare	native_identity	library_reader	binding	shape=identity decoder rejects malformed or duplicate or over-cap identity	parser
BC-LR	prepare	native_identity	library_reader	binding	acquisition=authoritative identity differs in run or attempt or image or inputs or protocol or fixture or build	identity
BC-LR	prepare	native_identity	library_reader	binding	producer=producer checkpoint or contract or executed-build binding differs	identity
BC-LR	execution	native_stage	library_reader	stream	read=actual stage read fails after a valid first record and identity	access
BC-LR	execution	native_stage	library_reader	stream	framing=partial or trailing non-LF stage record rejected	parser
BC-LR	execution	native_stage	library_reader	stream	shape=canonical stage decoder rejects malformed or duplicate fields	parser
BC-LR	execution	native_stage	library_reader	bounded	record=stage record exceeds its byte cap	protocol
BC-LR	execution	native_stage	library_reader	bounded	count=stage count exceeds its finite inventory	protocol
BC-LR	execution	native_stage	library_reader	inventory	empty=EOF without a positive stage inventory rejected	protocol
BC-LR	execution	native_adapter	library_adapter	stage	identity=adapter rejects wrong operation or member or publication or process or input or case binding	identity
BC-LR	execution	native_adapter	library_adapter	stage	order=adapter rejects duplicate or regressing sequence or missing edge or illegal completion	protocol
BC-LR	execution	native_adapter	library_adapter	stage	clock=adapter rejects an invalid same-process interval or cross-process pairing	identity
BC-LR	execution	native_adapter	library_adapter	stage	bounds=adapter rejects counter or aggregate bound overflow	protocol
BC-LR	execution	native_adapter	library_adapter	stage	evidence=adapter rejects missing task or all-obligation or handoff evidence	protocol
BC-LR	execution	native_adapter	library_reader	dispatch	failure=adapter invocation operational failure outside the five classified validation errors	child
BC-LR	serialize	native_stdout	library_writer	record	encode=canonical serialization call propagates without alternate output	protocol
BC-LR	serialize	native_stdout	library_writer	bounded	record=encoded observation exceeds its byte cap	protocol
BC-LR	serialize	native_stdout	library_writer	bounded	bytes=encoded output aggregate exceeds its byte cap	protocol
BC-LR	serialize	native_stdout	library_writer	stream	write=actual stdout write fails or short-writes	transport`

// The Series Wanted partition: the original fifteen leaves plus the thirty
// additional Series-owned gates of the S11 annex, registered beside the
// closure and Library partitions and never counted in the 618/95/713 census.
const retentionWantedTSV = `BC-WANTED	seed	catalogue	initialize	identity	status=repair canonical seed admission	identity
BC-WANTED	seed	scope	reconcile	population	identity=repair exact counts and digest	identity
BC-WANTED	execution	query	invoke	page	status=diagnose actual query or admission failure	access
BC-WANTED	execution	query	explain	index	identity=repair declared index or sorter plan	identity
BC-WANTED	execution	oracle	compare	coverage	identity=repair projection or coverage not budget	identity
BC-WANTED	execution	coverage	apply	batch	status=retain accepted checkpoint and reconcile batch	retain
BC-WANTED	execution	samples	validate	inventory	identity=repair missing or mixed sample identity or count	identity
BC-WANTED	execution	budget	judge	latency	bounds=real budget failure no threshold waiver	protocol
BC-WANTED	serialize	samples	encode	wire	shape=repair encoding; bounds=repair sample cap or protocol	protocol
BC-WANTED	publish	samples	create	staged_file	write=retain previous diagnostic or private work	retain
BC-WANTED	publish	samples	copy	complete_bytes	write=retain incomplete staged bytes no eligible result	retain
BC-WANTED	publish	samples	sync	staged_file	sync=retain incomplete publication	retain
BC-WANTED	publish	samples	rename	published_leaf	status=retain staged hash or relation	retain
BC-WANTED	publish	samples	sync	directory	sync=classify publication incomplete	publish
BC-WANTED	execution	query	normalize	input	shape=repair exact supported selector scalar or cursor input	parser
BC-WANTED	execution	query	admit	current_authority	denied=repair current scoped admission	identity
BC-WANTED	execution	query	snapshot	open	status=repair read or admission availability	access
BC-WANTED	execution	query	snapshot	identity	read=repair exact identity read	access
BC-WANTED	execution	query	snapshot	revisions	identity=repair inconsistent owning revision relationship	identity
BC-WANTED	execution	query	count	rows	status=repair count query or scan	access
BC-WANTED	execution	query	rows	page	status=repair page query acquisition	access
BC-WANTED	execution	query	rows	page	scan=repair row decoding or conversion	parser
BC-WANTED	execution	query	rows	page	rows_error=repair row iteration or read failure	access
BC-WANTED	execution	query	cursor	continuation	identity=repair original cursor binding	protocol
BC-WANTED	execution	query	control	delay	status=preserve cancellation or deadline no fast controlled sample	terminal
BC-WANTED	execution	oracle	read	base	status=repair oracle input acquisition	access
BC-WANTED	execution	oracle	compare	desired	identity=repair actual slot membership projection	protocol
BC-WANTED	execution	oracle	compare	available	identity=repair verified coverage projection	protocol
BC-WANTED	execution	oracle	compare	remaining	identity=repair remaining predicate	protocol
BC-WANTED	execution	oracle	compare	counts	identity=repair page count snapshot correspondence	protocol
BC-WANTED	execution	coverage	validate	receipt	identity=repair exact original committed receipt linkage	identity
BC-WANTED	execution	coverage	validate	member	identity=repair actual full member or target relationship	identity
BC-WANTED	execution	coverage	validate	mapping	identity=repair actual fenced mapping relationship	identity
BC-WANTED	execution	coverage	commit	projection	status=retain base and link facts reconcile actual commit	child
BC-WANTED	execution	writer	admit	block	status=repair actual writer or control admission	child
BC-WANTED	execution	writer	observe	progress	bounds=missing progress invalidates control	protocol
BC-WANTED	execution	writer	observe	waits	identity=repair actual witness linkage	protocol
BC-WANTED	execution	writer	control	block	bounds=control did not discriminate	protocol
BC-WANTED	execution	query	control	bypass	identity=repair real hook or control placement	protocol
BC-WANTED	execution	budget	judge	regression	bounds=real regression failure preserve absolute budget	protocol
BC-WANTED	serialize	samples	validate	roundtrip	identity=repair wire correspondence	protocol
BC-WANTED	publish	samples	mkdir	staging	write=preserve prior evidence repair stage creation	transport
BC-WANTED	publish	samples	chmod	staged_file	status=withhold unsafe staged file	publish
BC-WANTED	publish	samples	close	staged_file	status=preserve staged bytes and original primary	retain`

const retentionVersionTSV = `BC-M05	execution	version	authorize	owner	identity=deny new work and correct the exact authority binding	identity
BC-M05	execution	version	validate	policy_revision	identity=stale expected revision refuses without overwrite	protocol
BC-M05	execution	version	validate	retirement_path	status=ordinary scope reduction refuses as retirement_required	protocol
BC-M05	execution	version	commit	required_intent	status=explicit version transaction requires its intent in the same commit	child
BC-M05	execution	version	commit	transaction	status=enclosing commit acknowledgement	terminal
BC-M05	execution	assignment	validate	correspondence	identity=unverified or duplicate correspondence refuses assignment without overwrite	protocol
BC-M05	execution	assignment	commit	receipt	status=assignment receipt minted only after the durable file record commits	terminal
BC-M05	cleanup	terminal	append	cause	status=cleanup appends its cause and never deletes or overwrites the retained primary or terminal	cleanup`

// The Anime partition: the baseline3 pre-enhancement B0 identity checks and
// sample-writer bound, plus the fifteen loaded-convergence observers the
// later slice adds. Registered beside the closure, Library, Wanted and M05
// partitions and never counted in the 618/95/713 census.
const retentionAnimeTSV = `BC-ANIME	baseline	importer	compare	producer	identity=bind correct immutable B0 producer,not matcher guess	identity
BC-ANIME	baseline	fixture	compare	manifest	identity=decode and compare frozen labelled input and manifest identity	identity
BC-ANIME	serialize	samples	encode	bounded	write=complete result serialization or export fails after healthy checks	retain
BC-ANIME	selection	client	observe	selected	status=actual client selected observation unavailable or unknown	child
BC-ANIME	mapping	generation	pin	complete	status=complete generation pin cannot be acquired	child
BC-ANIME	mapping	scope	resolve	correspondence	identity=correspondence does not resolve to a verified scoped target	identity
BC-ANIME	publication	scope	compare	revision	identity=scope revision changed before effect acceptance	identity
BC-ANIME	publication	root	verify	identity	identity=root evidence does not verify against the admitted root	identity
BC-ANIME	publication	probe	observe	terminal	status=managed probe terminal unknown or failed	child
BC-ANIME	publication	transfer	observe	verified	status=verified transfer not observed	child
BC-ANIME	publication	bin	observe	preserved	status=recycle-bin preservation not observed	child
BC-ANIME	publication	flush	observe	durable	status=publication flush durability not observed	retain
BC-ANIME	publication	final	observe	verified	status=final path does not verify	identity
BC-ANIME	publication	links	observe	committed	status=canonical coverage links not committed	child
BC-ANIME	completion	queue	observe	terminal	identity=selected queue terminal does not resolve	identity
BC-ANIME	contention	workload	compare	progress	bounds=foreground or background progress outside inherited bounds	protocol
BC-ANIME	convergence	unchanged	compare	work	identity=unchanged work identity differs across duplicate polls	identity
BC-ANIME	convergence	changed	compare	revalidation	identity=changed evidence not revalidated	identity`

const retentionOperationTSV = `BD-RETAIN-WRITE	retention	diagnostics	close	store_root	status=owned store directory release fails	retain
BD-AUTHORITY	prepare	manifest,p,h,q,r,w1,w2,w3,w4,w5,w6,w7,runner	close	construction_handles	status=owned no-follow construction handle release fails	retain
BD-AUTHORITY	prepare	manifest,p,h,q,r,w1,w2,w3,w4,w5,w6,w7,runner	close	held_object	status=owned admitted object release fails	retain
BD-AUTHORITY	prepare	checker	dup	qualified_copy	status=qualified checker duplication fails	access
BD-AUTHORITY	prepare	checker	close	qualified_copy	status=owned qualified checker copy release fails	retain
BD-AUTHORITY	prepare	launch	pipe	original_channel	status=owned internal launch pipe allocation fails	access
BD-AUTHORITY	prepare	launch	pipe	stdin_channel	status=owned child stdin pipe allocation fails	access
BD-AUTHORITY	retention	custody	pipe	original_channel	status=owned custody pipe allocation fails	access
BD-AUTHORITY	prepare	runner	pipe	diagnostic_channel	status=owned runner diagnostic pipe allocation fails	retain
BD-AUTHORITY	prepare	launch	close	original_reader	status=owned launch reader release fails	retain
BD-AUTHORITY	prepare	launch	close	original_writer	status=owned launch producer release fails	retain
BD-AUTHORITY	prepare	launch	close	child_reader	status=owned child stdin reader release fails	retain
BD-AUTHORITY	prepare	launch	close	child_stdin	status=owned child stdin writer release fails	retain
BD-AUTHORITY	retention	custody	close	capture_reader	status=owned custody reader release fails	retain
BD-AUTHORITY	retention	custody	close	parent_writer	status=owned custody writer copy release fails	retain
BD-AUTHORITY	prepare	runner	close	diagnostic_reader	status=owned diagnostic reader release fails	retain
BD-AUTHORITY	prepare	runner	close	diagnostic_writer	status=owned diagnostic writer copy release fails	retain
BD-AUTHORITY	execution	runner	observe	diagnostic_drain	status=original diagnostic drain nonzero or unavailable	retain
BD-QCONTROL	diagnostic	token_lane,framer_transport	pipe	owned_channel	status=owned bounded transport allocation fails	access
BD-QCONTROL	diagnostic	token_lane,framer_transport	close	read_end	status=owned bounded transport reader release fails	retain
BD-QCONTROL	diagnostic	token_lane,framer_transport	close	write_end	status=owned bounded transport writer release fails	retain
BD-DOMAIN	execution	gate_release,gate_attached,gate_config	pipe	owned_channel	status=owned native gate transport allocation fails	access
BD-DOMAIN	execution	gate_release	close	parent_reader	status=owned release reader copy release fails	retain
BD-DOMAIN	execution	gate_release	close	write_end	status=owned release writer release fails	retain
BD-DOMAIN	execution	gate_attached,gate_config	close	read_end	status=owned attached or config reader release fails	retain
BD-DOMAIN	execution	gate_attached,gate_config	close	parent_writer	status=owned attached or config writer copy release fails	retain
BD-DOMAIN	prepare	mountinfo,boot_id,sys_dev,sys_partition,sys_start,sys_size,sys_parent_size,sys_diskseq,sys_namespace,sys_model,sys_serial,sys_firmware,sys_transport,sys_pci,sys_holders,sys_slaves	open	source	read=bounded native source acquisition fails	access
BD-DOMAIN	prepare	mountinfo,boot_id,sys_dev,sys_partition,sys_start,sys_size,sys_parent_size,sys_diskseq,sys_namespace,sys_model,sys_serial,sys_firmware,sys_transport,sys_pci,sys_holders,sys_slaves	read	source	read=bounded native source read fails	access
BD-DOMAIN	prepare	mountinfo,boot_id,sys_dev,sys_partition,sys_start,sys_size,sys_parent_size,sys_diskseq,sys_namespace,sys_model,sys_serial,sys_firmware,sys_transport,sys_pci	decode	source	shape=successfully read native source exceeds lexical or byte bounds	protocol
BD-DOMAIN	prepare	mountinfo,boot_id,sys_dev,sys_partition,sys_start,sys_size,sys_parent_size,sys_diskseq,sys_namespace,sys_model,sys_serial,sys_firmware,sys_transport,sys_pci,sys_holders,sys_slaves	close	source	status=owned native source release fails	retain
BD-DOMAIN	execution	init_stat,init_status,pidfd_info,init_limits	open	source	read=bounded native state source acquisition fails	access
BD-DOMAIN	execution	init_stat,init_status,pidfd_info,init_limits	read	source	read=bounded native state source read fails	access
BD-DOMAIN	execution	init_stat,init_status,pidfd_info,init_limits	decode	source	shape=successfully read native state source exceeds lexical or byte bounds	protocol
BD-DOMAIN	execution	init_stat,init_status,pidfd_info,init_limits	close	source	status=owned native state source release fails	retain
BD-QRECOUNT	retention	events	read	bounded_prefix	read=canonical recount input read fails	access
BD-QRECOUNT	retention	events	validate	committed_prefix	shape=canonical recount committed prefix or sequence malformed	protocol
BD-QRECOUNT	retention	events	validate	committed_bytes	bounds=canonical recount committed bytes exceed selected cap	retain
BD-AUTHORITY	prepare	owner_input	read	bounded_record	read=original declaration read or EOF fails	access
BD-AUTHORITY	prepare	owner_input	validate	canonical	shape=original declaration or invocation violates closed grammar	protocol
BD-AUTHORITY	prepare	owner_input	write	validated_record	write=validated declaration complete output fails	retain
BD-AUTHORITY	prepare	owner_input	close	validated_record	status=validated declaration output release fails	retain
BD-AUTHORITY	prepare	budget	validate	runner_pair	shape=runner original budget literal malformed	protocol
BD-AUTHORITY	prepare	budget	validate	helper_pair	shape=helper original budget arguments malformed	protocol
BD-AUTHORITY	prepare	budget	validate	original_pair	identity=helper pair opposes immutable runner originals	retain
BD-AUTHORITY	prepare	budget	read	monotonic_clock	read=original monotonic clock read fails	access
BD-AUTHORITY	prepare	budget	validate	monotonic_clock	bounds=successful monotonic reading unrepresentable	protocol
BD-AUTHORITY	prepare	budget	observe	monotonic_order	identity=local original clock observation goes backward	retain
BD-AUTHORITY	prepare	budget	check	original_lifetime	status=original deadline or acceptance based remaining cap exhausted	retain
BD-AUTHORITY	prepare	context	validate	original_record	shape=original context violates canonical acquire pair grammar	protocol
BD-AUTHORITY	prepare	context	validate	actual_binding	identity=actual context opposes independent original context	retain
BD-AUTHORITY	prepare	context	validate	publication_binding	identity=original publication opposes declared acquisition or protocol	retain
BD-DOMAIN	prepare	host_root	stat	metadata	read=literal host root metadata stat fails	access
BD-DOMAIN	prepare	profile	manifest	epoch	identity=actual current host boot or root opposes independent admission	access
BD-DOMAIN	prepare	host_ns	open	descriptor	read=original host namespace descriptor acquisition fails	access
BD-DOMAIN	prepare	host_ns	fstat	descriptor	read=original held host namespace metadata fails	access
BD-DOMAIN	prepare	host_ns	readlink	target	read=original host namespace link observation fails	access
BD-DOMAIN	prepare	host_ns	decode	target	shape=successful namespace target violates bounded kernel grammar	protocol
BD-DOMAIN	prepare	host_ns	close	held_descriptor	status=owned host namespace descriptor release fails	retain
BD-AUTHORITY	prepare	launch	fstat	descriptor	read=original held launch object metadata read fails	access
BD-AUTHORITY	prepare	launch	decode	metadata	shape=successful original runner metadata exceeds supported representation	protocol
BD-AUTHORITY	prepare	runner	pread	bytes	read=original held runner checksum read fails	access
BD-AUTHORITY	prepare	launch	validate	owner	identity=successful original runner custody metadata opposes admission	access
BD-AUTHORITY	prepare	launch	validate	expected	identity=successful original runner checksum opposes independent admission	retain
BD-PURGE	purge	inventory	read	empty_stdin	read=original empty-input reader or EOF fails	access
BD-PURGE	purge	inventory	validate	empty_stdin	shape=inventory input is nonempty	protocol
BD-PURGE	purge	inventory	write	digest	write=inventory digest complete output fails	retain
BD-PURGE	purge	inventory	close	digest	status=inventory digest output release fails	retain
BD-PURGE	purge	work	close	walk_handle	status=owned traversal or metadata probe release fails	retain
BD-PURGE	purge	work	close	root_handle	status=owned work root release fails	retain
BD-PURGE	purge	work	close	parent_handle	status=owned run parent release fails	retain
BD-PURGE	purge	work	validate	ownership	identity=successful rooted ownership or namespace comparison differs	retain
BD-PURGE	purge	work	validate	inventory	bounds=successful inventory metadata path count depth or preimage exceeds bounds	protocol
BD-PURGE	purge	work	open	rooted_object	status=descriptor relative no-follow object acquisition fails	access
BD-PURGE	purge	work	lock	lifecycle	status=nonblocking lifecycle or work ownership fails	retain
BD-PURGE	purge	work	sync	directory	sync=affected held directory durability fails	retain
BD-QCONTROL	diagnostic	q_call	validate	operation	shape=closed original operation invocation is malformed	protocol
BD-QCONTROL	diagnostic	control_slots	close	held_slot	status=owned read-only slot reference release fails	retain
BD-AUTHORITY	execution	work	dup	relay_copy	status=owned original work descriptor relay acquisition fails	access
BD-AUTHORITY	execution	work	close	relay_copy	status=owned original work descriptor relay release fails	retain
BD-QCONTROL	diagnostic	control_slots	open	control_roots	read=owned original control-directory acquisition fails	access
BD-QCONTROL	diagnostic	control_slots	close	control_roots	status=owned original control-directory-set release fails	retain
BD-QCONTROL	diagnostic	control_slots	lock	sole_writer	status=nonblocking original slot writer claim fails	retain
BD-QCONTROL	diagnostic	control_slots	validate	fixed_inventory	identity=original retained namespace or slot metadata differs	identity
BD-QCONTROL	diagnostic	control_slots	read	bounded_input	read=original bounded slot source read fails	access
BD-QCONTROL	diagnostic	control_slots	validate	retained_bytes	bounds=original slot emission exceeds selected bound	transport
BD-QCONTROL	diagnostic	control_slots	write	complete_record	write=original slot complete write fails	retain
BD-QCONTROL	diagnostic	control_slots	close	written_slot	status=owned original slot writer release fails	retain
BD-QCONTROL	diagnostic	control_slots	reuse	joined_generation	status=original generation join or acknowledgement is unavailable	retain
BC-PLACEMENT	prepare	parent_root	context	literal	shape=assigned-root literal is malformed	protocol
BC-PLACEMENT	prepare	parent_root	fstat	metadata	read=assigned-root metadata fails	access
BC-PLACEMENT	prepare	parent_root	validate	object	identity=assigned-root object differs	retain
BD-AUTHORITY	execution	work	flock	shared_holder	status=original runner work ownership fails	retain
BD-DOMAIN	execution	self_exe	read	bytes	read=native executable content read fails	access
BD-DOMAIN	execution	self_exe	hash	bytes	read=native executable hash extent or EOF differs	retain
BD-DOMAIN	execution	self_exe	validate	source	identity=native executable source changes	retain
BD-DOMAIN	execution	self_namespace	validate	association	identity=native namespace link and object differ	retain
BD-DOMAIN	execution	bootstrap	write	self_report	write=native complete observation write fails	retain
BD-AUTHORITY	execution	runner	waitid	original_child	read=original nonreaping wait observation fails	access
BD-AUTHORITY	execution	runner	validate	wait_observation	shape=successful wait observation violates ABI	protocol
BD-AUTHORITY	execution	runner	observe	reaper_identity	identity=exclusive original reaper identity unavailable	retain
BD-AUTHORITY	execution	runner	signal	original_group	status=original pinned process group signal fails	retain
BD-AUTHORITY	execution	runner	write	diagnostic_sink	write=original borrowed diagnostic sink write fails	retain
BD-AUTHORITY	retention	result	write	failure_report	write=original safe failure reporter write fails	retain
BD-DOMAIN	execution	host_namespace	close	mnt,pid,pid_for_children,user,net,uts,ipc,cgroup,time,time_for_children	status=original own namespace release fails	retain`

type retainNativeMapping struct {
	token, id, decision string
	zero, cleanup       bool
}

var retainNativeMappings = []retainNativeMapping{
	{"meta", "BD-DOMAIN:execution:bootstrap:validate:metadata:shape", "protocol", true, false},
	{"wopen", "BD-DOMAIN:execution:bootstrap:open:error_writer:status", "access", false, false},
	{"wstat", "BD-DOMAIN:execution:bootstrap:fstat:error_writer:read", "access", false, false},
	{"wtype", "BD-DOMAIN:execution:bootstrap:validate:writer_type:shape", "protocol", true, false},
	{"wbind", "BD-DOMAIN:execution:bootstrap:validate:writer_binding:identity", "retain", true, false},
	{"wfl", "BD-DOMAIN:execution:bootstrap:fcntl:writer_status_flags:read", "access", false, false},
	{"wfd", "BD-DOMAIN:execution:bootstrap:fcntl:writer_descriptor_flags:read", "access", false, false},
	{"wflags", "BD-DOMAIN:execution:bootstrap:validate:writer_flags:identity", "retain", true, false},
	{"wcap", "BD-DOMAIN:execution:bootstrap:fcntl:writer_capacity:read", "access", false, false},
	{"wbound", "BD-DOMAIN:execution:bootstrap:validate:writer_capacity:bounds", "protocol", true, false},
	{"ready", "BD-DOMAIN:execution:bootstrap:write:ready_frame:write", "retain", true, false},
	{"release", "BD-DOMAIN:execution:gate:observe:bootstrap_read:status", "retain", true, false},
	{"rshape", "BD-DOMAIN:execution:gate:validate:release_binding:identity", "retain", true, false},
	{"nlookup", "BD-DOMAIN:execution:bootstrap:lookup:unlinked_name:read", "access", false, false},
	{"nlinked", "BD-DOMAIN:execution:bootstrap:validate:unlinked_name:identity", "retain", true, false},
	{"nullopen", "BD-DOMAIN:execution:bootstrap:open:dev_null:status", "access", false, false},
	{"nulldup", "BD-DOMAIN:execution:bootstrap:dup3:stdin_zero:status", "retain", false, false},
	{"nullflags", "BD-DOMAIN:execution:bootstrap:fcntl:stdin_flags:read", "access", false, false},
	{"nullbind", "BD-DOMAIN:execution:bootstrap:validate:stdin_binding:identity", "retain", true, false},
	{"nullclose", "BD-DOMAIN:execution:bootstrap:close:dev_null_copy:status", "retain", false, true},
	{"cwdget", "BD-DOMAIN:execution:bootstrap:getcwd:original_cwd:read", "access", false, false},
	{"affget", "BD-DOMAIN:execution:bootstrap:sched_getaffinity:original_cpus:read", "access", false, false},
	{"persget", "BD-DOMAIN:execution:bootstrap:personality:original_personality:read", "access", false, false},
	{"nofileset", "BD-DOMAIN:execution:bootstrap:setrlimit:original_nofile:status", "retain", false, false},
	{"nofileget", "BD-DOMAIN:execution:bootstrap:getrlimit:original_nofile:read", "access", false, false},
	{"nofilebind", "BD-DOMAIN:execution:bootstrap:validate:original_nofile:identity", "retain", true, false},
	{"maskset", "BD-DOMAIN:execution:bootstrap:rt_sigprocmask:original_mask:status", "retain", false, false},
	{"maskget", "BD-DOMAIN:execution:bootstrap:rt_sigprocmask:original_mask:read", "access", false, false},
	{"ignset", "BD-DOMAIN:execution:bootstrap:rt_sigaction:original_ignore:status", "retain", false, false},
	{"ignget", "BD-DOMAIN:execution:bootstrap:rt_sigaction:original_ignore:read", "access", false, false},
	{"limget", "BD-DOMAIN:execution:bootstrap:getrlimit:original_limits:read", "access", false, false},
	{"ff", "BD-DOMAIN:execution:bootstrap:fcntl:original_fd_flags:read", "access", false, false},
	{"statebind", "BD-DOMAIN:execution:bootstrap:validate:original_state:identity", "retain", true, false},
	{"lookup", "BD-DOMAIN:execution:bootstrap:lookup:original_path:status", "retain", true, false},
	{"intent", "BD-DOMAIN:execution:bootstrap:write:exec_intent:write", "retain", true, false},
	{"exec", "BD-DOMAIN:execution:bootstrap:exec:original_workload:status", "retain", false, false},
	{"so", "BD-DOMAIN:execution:native_status:open:source:read", "access", false, false},
	{"sr", "BD-DOMAIN:execution:native_status:read:source:read", "access", true, false},
	{"sd", "BD-DOMAIN:execution:native_status:decode:source:shape", "protocol", true, false},
	{"sc", "BD-DOMAIN:execution:native_status:close:source:status", "retain", false, true},
	{"to", "BD-DOMAIN:execution:native_stat:open:source:read", "access", false, false},
	{"tr", "BD-DOMAIN:execution:native_stat:read:source:read", "access", true, false},
	{"td", "BD-DOMAIN:execution:native_stat:decode:source:shape", "protocol", true, false},
	{"tc", "BD-DOMAIN:execution:native_stat:close:source:status", "retain", false, true},
	{"fo", "BD-DOMAIN:execution:native_fd_directory:open:source:read", "access", false, false},
	{"fr", "BD-DOMAIN:execution:native_fd_directory:read:source:read", "access", false, false},
	{"fd", "BD-DOMAIN:execution:native_fd_directory:decode:source:shape", "protocol", true, false},
	{"fc", "BD-DOMAIN:execution:native_fd_directory:close:source:status", "retain", false, true},
}

func retainNativeMap(token string) (retainNativeMapping, bool) {
	for _, row := range retainNativeMappings {
		if row.token == token {
			return row, true
		}
	}
	for i, base := range retainSelfBases {
		if len(token) != len(base)+1 || !strings.HasPrefix(token, base) {
			continue
		}
		var emitter, check, decision string
		cleanup, zero := false, false
		switch token[len(base)] {
		case 'o':
			emitter, check, decision = "open", "read", "access"
		case 'f':
			emitter, check, decision = "fstat", "read", "access"
		case 'l':
			if i < 2 {
				return retainNativeMapping{}, false
			}
			emitter, check, decision = "readlink", "read", "access"
		case 'v':
			if i < 3 {
				return retainNativeMapping{}, false
			}
			emitter, check, decision = "fstatfs", "read", "access"
		case 'd':
			emitter, check, decision, zero = "decode", "shape", "protocol", true
		case 'c':
			emitter, check, decision, cleanup = "close", "status", "retain", true
		default:
			continue
		}
		return retainNativeMapping{token, "BD-DOMAIN:execution:self_" + retainSelfNames[i] + ":" + emitter + ":object:" + check,
			decision, zero, cleanup}, true
	}
	switch token {
	case "exr":
		return retainNativeMapping{token, "BD-DOMAIN:execution:self_exe:read:bytes:read", "access", false, false}, true
	case "exh":
		return retainNativeMapping{token, "BD-DOMAIN:execution:self_exe:hash:bytes:read", "retain", true, false}, true
	case "exb":
		return retainNativeMapping{token, "BD-DOMAIN:execution:self_exe:validate:source:identity", "retain", true, false}, true
	case "nsb":
		return retainNativeMapping{token, "BD-DOMAIN:execution:self_namespace:validate:association:identity", "retain", true, false}, true
	case "swrite":
		return retainNativeMapping{token, "BD-DOMAIN:execution:bootstrap:write:self_report:write", "retain", true, false}, true
	}
	return retainNativeMapping{}, false
}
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
	retentionRows         = mustRetentionRows()
	retentionTable        = mustRetentionLeaves(retentionRows)
	retentionLibraryTable = mustRetentionLibraryLeaves()
	retentionWantedTable  = mustRetentionWantedLeaves()
	retentionVersionTable = mustRetentionVersionLeaves()
	retentionAnimeTable   = mustRetentionAnimeLeaves()
	retentionOperations   = mustRetentionOperations()
	retentionByID         = retentionIndex(retentionTable, retentionOperations, retentionLibraryTable, retentionWantedTable, retentionVersionTable, retentionAnimeTable)
	retentionDecisions    = map[string]bool{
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
	retentionStages = retentionStageSet(append(append(append(append([]retentionLeaf{}, retentionTable...), retentionLibraryTable...), retentionWantedTable...), retentionAnimeTable...))
)

// observation_auto is a private input spelling; retained events use observation.
func retainObservationOutcome(boundaryID, check, selected string) string {
	if selected == "ineligible" {
		return "ineligible"
	}
	// Matches the ID-specific non-actionable exemption in retainEventActionable:
	// a zero-exit child without the deferred envelope writer has nothing to transfer.
	if selected == "unavailable" && boundaryID == "BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status" {
		return "unavailable"
	}
	if check == "read" || check == "sync" {
		return "unavailable"
	}
	return "failed"
}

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

func mustRetentionOperations() []retentionLeaf {
	rows, err := parseRetentionRows(retentionOperationTSV)
	if err != nil {
		panic(err)
	}
	leaves, err := expandRetention(rows)
	if err != nil {
		panic(err)
	}
	return leaves
}

// mustRetentionLibraryLeaves expands the separately registered Library
// native-provider table. It is indexed beside the closure table for lookup
// but never counted in the closure 618/95/713 partition.
func mustRetentionLibraryLeaves() []retentionLeaf {
	rows, err := parseRetentionRows(retentionLibraryTSV)
	if err != nil {
		panic(err)
	}
	leaves, err := expandRetention(rows)
	if err != nil {
		panic(err)
	}
	if len(leaves) != retainLibraryLeaves || countPrefix(leaves, "BC-LR") != retainLibraryLeaves {
		panic("library native-provider leaf count drifted")
	}
	return leaves
}

// mustRetentionWantedLeaves expands the separately registered Series Wanted
// table. It is indexed beside the closure table for lookup but never counted
// in the closure 618/95/713 partition or the Library partition.
func mustRetentionWantedLeaves() []retentionLeaf {
	rows, err := parseRetentionRows(retentionWantedTSV)
	if err != nil {
		panic(err)
	}
	leaves, err := expandRetention(rows)
	if err != nil {
		panic(err)
	}
	if len(leaves) != retainWantedLeaves || countPrefix(leaves, "BC-WANTED") != retainWantedLeaves {
		panic("series wanted leaf count drifted")
	}
	return leaves
}

// mustRetentionVersionLeaves expands the separately registered M05 version
// table. It is indexed beside the closure tables for lookup but never
// counted in the closure, Library or Wanted partitions. The cleanup row
// names the survival rule the writer tests assert: cleanup appends its
// cause and can never delete or overwrite the retained primary/terminal.
func mustRetentionVersionLeaves() []retentionLeaf {
	rows, err := parseRetentionRows(retentionVersionTSV)
	if err != nil {
		panic(err)
	}
	leaves, err := expandRetention(rows)
	if err != nil {
		panic(err)
	}
	if len(leaves) != retainVersionLeaves || countPrefix(leaves, "BC-M05") != retainVersionLeaves {
		panic("m05 version leaf count drifted")
	}
	return leaves
}

// mustRetentionAnimeLeaves expands the separately registered Anime baseline3
// table. It is indexed beside the closure tables for lookup but never counted
// in the closure, Library, Wanted or M05 partitions.
func mustRetentionAnimeLeaves() []retentionLeaf {
	rows, err := parseRetentionRows(retentionAnimeTSV)
	if err != nil {
		panic(err)
	}
	leaves, err := expandRetention(rows)
	if err != nil {
		panic(err)
	}
	if len(leaves) != retainAnimeLeaves || countPrefix(leaves, "BC-ANIME") != retainAnimeLeaves {
		panic("anime baseline leaf count drifted")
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

func retentionIndex(groups ...[]retentionLeaf) map[string]retentionLeaf {
	size := 0
	for _, leaves := range groups {
		size += len(leaves)
	}
	m := make(map[string]retentionLeaf, size)
	for _, leaves := range groups {
		for _, l := range leaves {
			id := l.ID()
			if _, dup := m[id]; dup {
				panic("duplicate retention ID " + id)
			}
			m[id] = l
		}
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
	Schema         int64           `json:"schema"`
	Attempt        string          `json:"attempt"`
	Seq            int64           `json:"seq"`
	BoundaryID     string          `json:"boundary_id"`
	Stage          string          `json:"stage"`
	Resource       string          `json:"resource"`
	Emitter        string          `json:"emitter"`
	Predicate      string          `json:"predicate"`
	Check          string          `json:"check"`
	Family         string          `json:"family"`
	Outcome        string          `json:"outcome"`
	OriginalExit   exitValue       `json:"original_exit"`
	ProducerExit   exitValue       `json:"producer_exit"`
	SinkExit       exitValue       `json:"sink_exit"`
	Observation    int64           `json:"observation"`
	Operation      int64           `json:"operation"`
	Completed      int64           `json:"completed"`
	Reason         string          `json:"reason"`
	OriginalSource json.RawMessage `json:"original_source,omitempty"`
}

func (e retainEvent) valid(identity retainIdentity, expected retainExpectedPublication) (int64, error) {
	if e.Schema != retainSchema || e.Attempt != identity.Attempt || !validLowerHex(e.Attempt, 32) ||
		e.Seq < 1 || e.Seq > int64(expected.capacities().events) {
		return 0, errRetainSourceShape
	}
	leaf, ok := lookupRetention(e.BoundaryID)
	if !ok || leaf.Stage != e.Stage || leaf.Resource != e.Resource || leaf.Emitter != e.Emitter ||
		leaf.Predicate != e.Predicate || leaf.Check != e.Check {
		return 0, errRetainSourceShape
	}
	if !retentionFamilies[e.Family] || !retentionOutcomes[e.Outcome] ||
		e.Observation < 0 || e.Observation > retainMaxOperation ||
		e.Operation < 0 || e.Operation > retainMaxOperation ||
		e.Completed < 0 || e.Completed > retainMaxOperation || !validRetainReason(e.Reason) {
		return 0, errRetainSourceShape
	}
	for _, exit := range [...]exitValue{e.OriginalExit, e.ProducerExit, e.SinkExit} {
		if !exit.Unavailable && (exit.Value < 0 || exit.Value > 255) {
			return 0, errRetainSourceShape
		}
	}
	if len(e.OriginalSource) == 0 {
		if e.OriginalExit.Unavailable || !strings.HasPrefix(e.BoundaryID, "BD-") {
			return 0, errRetainSourceShape
		}
		return 0, nil
	}
	occurrence, source, err := decodeRetainSourceOccurrence(e.OriginalSource, identity, expected)
	if err != nil {
		return 0, err
	}
	if !validRetainReason(source.Status) || !validRetainReason(source.Failure.Reason) {
		return 0, errRetainSourceShape
	}
	failure := source.Failure
	if e.BoundaryID != failure.BoundaryID || e.Stage != failure.Stage || e.Resource != failure.Resource ||
		e.Emitter != failure.Emitter || e.Predicate != failure.Predicate || e.Check != failure.Check ||
		e.Reason != failure.Reason || e.Family != source.Family || e.Outcome != source.Outcome ||
		e.OriginalExit != source.OriginalExit || e.ProducerExit != source.ProducerExit || e.SinkExit != source.SinkExit ||
		e.Observation != source.Observation || e.Operation != source.Operation || e.Completed != source.Completed {
		return 0, errRetainSourceBinding
	}
	return occurrence.SourceOrder, nil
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
	if t.WorkState != "not_created" && t.WorkState != "private_retained" {
		return errors.New("work state")
	}
	if len(t.Cleanup) > 64 {
		return errors.New("cleanup")
	}
	if t.State == "complete" {
		if string(t.Primary) != `"none"` || t.ChildExit.Unavailable || t.ChildExit.Value != 0 ||
			!t.Published || t.WorkState != "private_retained" || t.ArtifactState != "durable" {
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

func decodeEvent(data []byte, identity retainIdentity, expected retainExpectedPublication) (retainEvent, int64, error) {
	var event retainEvent
	if len(data)+1 > expected.capacities().record {
		return event, 0, errRetainCap
	}
	if err := expected.matches(identity); err != nil {
		return event, 0, err
	}
	if decodeRetainCanonical(data, &event) != nil {
		return event, 0, errRetainSourceShape
	}
	order, err := event.valid(identity, expected)
	return event, order, err
}

func decodeTerminal(data []byte, identity retainIdentity, expected retainExpectedPublication) (retainTerminal, error) {
	var terminal retainTerminal
	if len(data) > expected.capacities().terminal {
		return terminal, errRetainCap
	}
	if err := expected.matches(identity); err != nil {
		return terminal, err
	}
	if _, err := decodeStrictObject(data, retainTerminalKeys); err != nil {
		return terminal, err
	}
	if err := json.Unmarshal(data, &terminal); err != nil {
		return terminal, err
	}
	if terminal.EventCount > int64(expected.capacities().events) {
		return terminal, errRetainCap
	}
	validated := terminal
	// Historical erasing results remain readable, never newly producible.
	if validated.WorkState == "removed_after_success" {
		validated.WorkState = "private_retained"
	}
	if err := validated.valid(); err != nil {
		return terminal, err
	}
	if terminal.Attempt != identity.Attempt {
		return terminal, errRetainSourceBinding
	}
	if string(terminal.Primary) != `"none"` {
		event, _, err := decodeEvent(terminal.Primary, identity, expected)
		if err != nil || event.Seq > terminal.EventCount {
			return terminal, errors.Join(err, errRetainSourceBinding)
		}
	}
	seen := make(map[int64]bool, len(terminal.Cleanup))
	for _, raw := range terminal.Cleanup {
		event, _, err := decodeEvent(raw, identity, expected)
		if err != nil || event.Seq > terminal.EventCount || seen[event.Seq] {
			return terminal, errors.Join(err, errRetainSourceBinding)
		}
		seen[event.Seq] = true
	}
	return terminal, nil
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
	if _, ok := err.(retainLeafError); ok {
		return err
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		parts := joined.Unwrap()
		qualified := make([]error, len(parts))
		for i, part := range parts {
			qualified[i] = retainLeaf(id, part)
		}
		return errors.Join(qualified...)
	}
	var leaf retainLeafError
	if errors.As(err, &leaf) {
		return err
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

func reportRetainFailure(w io.Writer, err error) error {
	if err == nil {
		return nil
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, part := range joined.Unwrap() {
			if reportErr := reportRetainFailure(w, part); reportErr != nil {
				return reportErr
			}
		}
		return nil
	}
	line := "retention: operation failed\n"
	if leaf, ok := err.(retainLeafError); ok {
		line = "retention: " + leaf.id + "\n"
	} else if wrapped, ok := err.(interface{ Unwrap() error }); ok {
		return reportRetainFailure(w, wrapped.Unwrap())
	}
	return retainLeaf("BD-AUTHORITY:retention:result:write:failure_report:write",
		retainCompleteWrite(w, []byte(line)))
}

// retainOps is the writer's durability seam. Production wires the real file
// and directory operations; the delegated Sync/Rename leaves are reached by
// passing a failing operation from the test, never by a production flag.
type retainOps struct {
	closeRoot       func(*os.Root) error
	open            func(string, int, os.FileMode) (*os.File, error)
	openAt          func(int, string, int, os.FileMode) (*os.File, error)
	dirent          func(int, []byte) (int, error)
	stat            func(string, *syscall.Stat_t) error
	readlink        func(string, []byte) (int, error)
	fstat           func(int, *syscall.Stat_t) error
	fstatAt         func(int, string, *syscall.Stat_t) error
	pread           func(int, []byte, int64) (int, error)
	fstatfs         func(int, *syscall.Statfs_t) error
	mountID         func(int, bool) (uint64, error)
	physicalDevice  func(int, uint64) (uint64, error)
	physicalStatfs  func(int, *syscall.Statfs_t) error
	physicalMountID func(int, bool) (uint64, error)
	physicalOpen    func(string, int, os.FileMode) (*os.File, error)
	fcntl           func(uintptr, int, int) (uintptr, error)
	pipe            func() (*os.File, *os.File, error)
	readDeadline    func(*os.File, time.Time) error
	writeDeadline   func(*os.File, time.Time) error
	setrlimit       func(int, *syscall.Rlimit) error
	getrlimit       func(int, *syscall.Rlimit) error
	signalAction    func(int, *retainNativeAction, *retainNativeAction) error
	signalMask      func(*uint64, bool) error
	getcwd          func([]byte) (int, error)
	getaffinity     func(int, []byte) (int, error)
	personality     func(uintptr) (uintptr, error)
	nativeWrite     func(int, []byte) (int, error)
	startClient     func(*exec.Cmd) (int, error)
	waitid          func(int, *retainRunnerSiginfo) error
	signalClient    func(int, syscall.Signal) error
	close           func(*os.File) error
	write           func(*os.File, []byte) (int, error)
	read            func(*os.File, []byte) (int, error)
	sync            func(*os.File) error
	renameAt        func(int, string, int, string) error
	exchange        func(int, string, int, string) error
	unlinkAt        func(int, string) error
	verify          func(string, syscall.Stat_t, os.FileMode) error
}

var (
	errRetainLock           = errors.New("lock")
	errRetainRoot           = errors.New("root")
	errRetainIdentity       = errors.New("identity")
	errRetainCustodyBinding = errors.New("custody binding")
	errRetainCap            = errors.New("cap")
	errRetainTorn           = errors.New("partial event suffix")
	errRetainDeadline       = errors.New("helper deadline")
)

func realRetainOps() retainOps {
	return retainOps{
		write:        func(f *os.File, p []byte) (int, error) { return f.Write(p) },
		sync:         func(f *os.File) error { return f.Sync() },
		renameAt:     func(od int, op string, nd int, np string) error { return syscall.Renameat(od, op, nd, np) },
		exchange:     func(od int, op string, nd int, np string) error { return renameExchangeAt(od, op, nd, np) },
		unlinkAt:     func(dirfd int, name string) error { return syscall.Unlinkat(dirfd, name) },
		setrlimit:    syscall.Setrlimit,
		getrlimit:    syscall.Getrlimit,
		signalAction: retainNativeSignalAction,
		signalMask:   retainNativeSignalMask,
		getcwd:       syscall.Getcwd,
		getaffinity:  retainNativeAffinity,
		personality:  retainNativePersonality,
		nativeWrite:  syscall.Write,
		startClient:  retainStartClient,
	}
}

func retainStartClient(cmd *exec.Cmd) (int, error) {
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	return cmd.Process.Pid, nil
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
	dir              string
	f                *os.File
	ops              retainOps
	expected         retainExpectedPublication
	owner            *retainHeldInput
	expectedIdentity retainIdentity
	identityPinned   bool
}

func (h *retainHeldInput) openRetainStore(dir string) (*retainStore, error) {
	if h.owner.expected.kind != retainExpectedAcquire {
		return nil, retainLeaf("BD-AUTHORITY:prepare:context:validate:original_record:shape", errRetainIdentity)
	}
	if dir == "" {
		return nil, errors.New("dir")
	}
	if h.store != nil && h.store.f != nil {
		return nil, errRetainIdentity
	}
	if err := h.releaseReady(h.budget); err != nil {
		return nil, err
	}
	fd, err := syscall.Open(dir, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return h.retainStoreOpened(dir, os.NewFile(uintptr(fd), dir))
}

func (h *retainHeldInput) retainStoreOpened(dir string, f *os.File) (*retainStore, error) {
	fd := int(f.Fd())
	s := &retainStore{dir: dir, f: f, ops: h.ops, expected: h.owner.expected, owner: h}
	h.store = s
	if err := h.releaseReady(h.budget); err != nil {
		return nil, err
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, errors.Join(errRetainLock, s.close())
	}
	if err := h.releaseReady(h.budget); err != nil {
		return nil, err
	}
	fi, err := f.Stat()
	if err != nil {
		return nil, errors.Join(err, s.close())
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok || int(st.Uid) != os.Geteuid() || fi.Mode().Perm() != 0700 || !fi.IsDir() {
		return nil, errors.Join(errRetainRoot, s.close())
	}
	return s, nil
}

func (s *retainStore) close() error {
	if s.f == nil {
		return nil
	}
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return err
	}
	err := retainLeaf("BD-RETAIN-WRITE:retention:diagnostics:close:store_root:status", s.ops.release(s.f))
	s.f = nil
	return err
}

func (ops retainOps) release(f *os.File) error {
	if ops.close != nil {
		return ops.close(f)
	}
	return f.Close()
}

func (s *retainStore) closeFile(f *os.File, name, role string) error {
	var resource string
	switch name {
	case "identity.json":
		resource = "identity"
	case "events.jsonl":
		resource = "events"
	case "terminal.json", "terminal.json.part":
		resource = "terminal"
	default:
		panic("undeclared retention artifact")
	}
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return err
	}
	if s.owner.storeFile != f || s.owner.storeFileName != name || s.owner.storeFileRole != role {
		return errRetainIdentity
	}
	err := retainLeaf("BD-RETAIN-WRITE:retention:"+resource+":close:"+role+":status", s.ops.release(f))
	s.owner.storeFile = nil
	s.owner.storeFileName, s.owner.storeFileRole = "", ""
	return err
}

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
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return st, err
	}
	if s.owner.storeFile != nil {
		return st, errRetainIdentity
	}
	fd, err := syscall.Openat(int(s.f.Fd()), name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return st, err
	}
	f := os.NewFile(uintptr(fd), name)
	s.owner.storeFile, s.owner.storeFileName, s.owner.storeFileRole = f, name, "metadata_probe"
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return st, err
	}
	err = syscall.Fstat(fd, &st)
	return st, errors.Join(err, s.closeFile(f, name, "metadata_probe"))
}

func (s *retainStore) write(f *os.File, p []byte) (int, error) {
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return 0, err
	}
	write := s.ops.write
	if write == nil {
		write = (*os.File).Write
	}
	n, err := write(f, p)
	if err == nil && n != len(p) {
		if n == 0 {
			err = io.ErrNoProgress
		} else {
			err = io.ErrShortWrite
		}
	}
	return n, err
}

func (s *retainStore) checkFile(name string, wantPerm os.FileMode) error {
	st, err := s.statFile(name)
	if err != nil {
		return err
	}
	return s.checkStat(name, st, wantPerm)
}

func (s *retainStore) checkStat(name string, st syscall.Stat_t, wantPerm os.FileMode) error {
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
	var original syscall.Stat_t
	if flag&syscall.O_CREAT == 0 {
		var err error
		original, err = s.statFile(name)
		if err != nil {
			return nil, err
		}
		if err := s.checkStat(name, original, 0600); err != nil {
			return nil, err
		}
	}
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return nil, err
	}
	if s.owner.storeFile != nil {
		return nil, errRetainIdentity
	}
	fd, err := syscall.Openat(int(s.f.Fd()), name, flag|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	role := "read_input"
	if flag&(syscall.O_WRONLY|syscall.O_RDWR) != 0 {
		role = "written_artifact"
	}
	s.owner.storeFile, s.owner.storeFileName, s.owner.storeFileRole = f, name, role
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return nil, err
	}
	if flag&syscall.O_CREAT != 0 {
		if err := syscall.Fchmod(fd, 0600); err != nil {
			return nil, errors.Join(err, s.closeFile(f, name, role))
		}
	} else {
		var actual syscall.Stat_t
		if err := syscall.Fstat(fd, &actual); err != nil {
			return nil, errors.Join(err, s.closeFile(f, name, role))
		}
		actual.Atim = original.Atim
		if actual != original {
			return nil, errors.Join(errRetainIdentity, s.closeFile(f, name, role))
		}
	}
	return f, nil
}

func (s *retainStore) read(name string, max int) ([]byte, error) {
	f, err := s.openFile(name, syscall.O_RDONLY)
	if err != nil {
		return nil, err
	}
	data, rerr := s.owner.readFile(f, int64(max), s.owner.budget)
	if rerr == nil && len(data) > max {
		rerr = errRetainCap
	}
	cerr := s.closeFile(f, name, "read_input")
	if rerr != nil || cerr != nil {
		return nil, errors.Join(rerr, cerr)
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
		if err := s.owner.releaseReady(s.owner.budget); err != nil {
			return err
		}
		werr = s.ops.sync(f)
		if werr != nil {
			werr = retainLeaf(l.sync, werr)
		}
	} else {
		werr = retainLeaf(l.write, werr)
	}
	cerr := s.closeFile(f, name, "written_artifact")
	if werr != nil || cerr != nil {
		return errors.Join(werr, cerr)
	}
	return retainLeaf(l.identity, s.checkFile(name, 0600))
}

func (s *retainStore) replace(name string, data []byte, l retainLeaves) error {
	if len(data) > s.expected.capacities().terminal {
		bounds := l.bounds
		if bounds == "" {
			bounds = l.write
		}
		return retainLeaf(bounds, errRetainCap)
	}
	part := name + ".part"
	partLeaves := retainLeaves{create: l.create, write: l.write, identity: l.identity, sync: l.sync}
	if err := s.create(part, data, partLeaves); err != nil {
		return err
	}
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return err
	}
	if err := s.ops.renameAt(int(s.f.Fd()), part, int(s.f.Fd()), name); err != nil {
		return retainLeaf(l.rename, err)
	}
	if err := s.checkFile(name, 0600); err != nil {
		return retainLeaf(l.rename, err)
	}
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return err
	}
	if err := s.ops.sync(s.f); err != nil {
		return retainLeaf(l.dirSync, err)
	}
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
	if len(data) > s.expected.capacities().terminal {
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
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return err
	}
	if err := s.ops.exchange(int(s.f.Fd()), part, int(s.f.Fd()), name); err != nil {
		return retainLeaf(l.rename, err)
	}
	if err := s.checkFile(name, 0600); err != nil {
		return retainLeaf(l.rename, err)
	}
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return err
	}
	if err := s.ops.sync(s.f); err != nil {
		return retainLeaf(l.dirSync, err)
	}
	current, err := s.read(name, s.expected.capacities().terminal)
	if err != nil {
		return retainLeaf(l.rename, err)
	}
	if !bytes.Equal(current, data) {
		return retainLeaf(l.rename, errors.New("successor"))
	}
	if !pending {
		return nil
	}
	predecessor, err := s.read(part, s.expected.capacities().terminal)
	if err != nil {
		return retainLeaf(l.unlink, err)
	}
	if !bytes.Equal(predecessor, oldRaw) {
		return retainLeaf(l.unlink, errors.New("predecessor"))
	}
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return err
	}
	if err := s.ops.unlinkAt(int(s.f.Fd()), part); err != nil {
		return retainLeaf(l.unlink, err)
	}
	if err := s.owner.releaseReady(s.owner.budget); err != nil {
		return err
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
	identity, err := decodeIdentity(data)
	if err != nil {
		return retainIdentity{}, err
	}
	if err := s.expected.matches(identity); err != nil {
		return retainIdentity{}, err
	}
	if s.identityPinned && identity != s.expectedIdentity {
		return retainIdentity{}, errRetainIdentity
	}
	s.expectedIdentity, s.identityPinned = identity, true
	return identity, nil
}

func (s *retainStore) terminal() (retainTerminal, []byte, error) {
	identity, err := s.identity()
	if err != nil {
		return retainTerminal{}, nil, err
	}
	data, err := s.read("terminal.json", s.expected.capacities().terminal)
	if err != nil {
		return retainTerminal{}, nil, err
	}
	terminal, err := decodeTerminal(data, identity, s.expected)
	if err != nil {
		return terminal, data, err
	}
	if terminal.EventCount == 0 {
		return terminal, data, nil
	}
	_, relation, err := s.selectTerminal(&terminal, identity, false)
	if err != nil {
		return terminal, data, errors.Join(errRetainIdentity, err)
	}
	return terminal, data, relation
}

func (s *retainStore) selectTerminal(t *retainTerminal, identity retainIdentity, materialize bool) (retainJournalSummary, error, error) {
	if len(t.Cleanup) > 64 || t.EventCount < 0 || t.EventCount > int64(s.expected.capacities().events) {
		return retainJournalSummary{}, errRetainIdentity, nil
	}
	var sequences [65]int64
	var references [65]bool
	var selected [65]json.RawMessage
	count := 1 + len(t.Cleanup)
	rawAt := func(index int) json.RawMessage {
		if index == 0 {
			return t.Primary
		}
		return t.Cleanup[index-1]
	}
	for i := range count {
		raw := rawAt(i)
		if string(raw) == `"none"` {
			if i != 0 {
				return retainJournalSummary{}, errRetainIdentity, nil
			}
			selected[i] = raw
			continue
		}
		var reference retainEventReference
		if materialize && decodeRetainCanonical(raw, &reference) == nil {
			if reference.Attempt != identity.Attempt {
				return retainJournalSummary{}, errRetainIdentity, nil
			}
			sequences[i], references[i] = reference.Seq, true
		} else {
			event, _, err := decodeEvent(raw, identity, s.expected)
			if err != nil {
				return retainJournalSummary{}, errors.Join(errRetainIdentity, err), nil
			}
			sequences[i] = event.Seq
		}
		if sequences[i] < 1 || sequences[i] > t.EventCount {
			return retainJournalSummary{}, errRetainIdentity, nil
		}
	}
	var relation error
	summary, err := s.walkEvents(func(event retainEvent) {
		if relation != nil || event.Seq > t.EventCount {
			return
		}
		if t.State == "complete" && len(event.OriginalSource) != 0 {
			relation = errRetainIdentity
			return
		}
		var canonical []byte
		for i := range count {
			if sequences[i] != event.Seq {
				continue
			}
			if canonical == nil {
				canonical = encodeJSON(event)
			}
			if !references[i] && !bytes.Equal(rawAt(i), canonical) {
				relation = errRetainIdentity
				return
			}
			selected[i] = canonical
		}
	})
	if err != nil {
		return summary, nil, err
	}
	if relation != nil || materialize && summary.count != t.EventCount || !materialize && summary.count < t.EventCount {
		return summary, errRetainIdentity, nil
	}
	primary := summary.primary
	if primary > t.EventCount {
		primary = 0
	}
	if sequences[0] != primary {
		return summary, errRetainIdentity, nil
	}
	for i := range count {
		if selected[i] == nil {
			return summary, errRetainIdentity, nil
		}
	}
	if materialize {
		t.Primary = selected[0]
		copy(t.Cleanup, selected[1:count])
	}
	return summary, nil, nil
}

// walkEvents validates the bounded committed prefix without retaining a journal
// copy. A torn final line remains uncommitted; read and Close failures take
// precedence over interpretations of bytes whose transport did not complete.
type retainJournalSummary struct {
	count, sourceCount, bytes int64
	primary                   int64
	stage                     string
	incomplete                bool
}

type retainJournalReader struct {
	reader  io.Reader
	failure error
}

func (r *retainJournalReader) Read(data []byte) (int, error) {
	n, err := r.reader.Read(data)
	if n == 0 && err == nil {
		err = io.ErrNoProgress
	}
	if err != nil && err != io.EOF {
		r.failure = err
	}
	return n, err
}

func (s *retainStore) walkEvents(visit func(retainEvent)) (retainJournalSummary, error) {
	summary := retainJournalSummary{stage: "prepare"}
	identity, err := s.identity()
	if err != nil {
		return summary, err
	}
	file, err := s.openFile("events.jsonl", syscall.O_RDONLY)
	if err != nil {
		return summary, err
	}
	read := s.ops.read
	if read == nil {
		read = (*os.File).Read
	}
	limits := s.expected.capacities()
	source := &retainJournalReader{reader: retainAdmittedReader{s.owner, s.owner.budget,
		retainFileReader{file, read}}}
	reader := bufio.NewReaderSize(io.LimitReader(source, int64(limits.journal)+1), 8192)
	var readErr, decodeErr error
	var lines, lineBytes int64
	fragmented := false
	for {
		part, err := reader.ReadSlice('\n')
		summary.bytes += int64(len(part))
		lineBytes += int64(len(part))
		if source.failure != nil {
			readErr = source.failure
			break
		}
		if summary.bytes > int64(limits.journal) {
			readErr = errRetainCap
			break
		}
		if err == bufio.ErrBufferFull {
			fragmented = true
			continue
		}
		if err == io.EOF {
			summary.incomplete = lineBytes != 0
			break
		}
		if err != nil {
			readErr = err
			break
		}
		lines++
		if decodeErr == nil {
			if fragmented || lineBytes > int64(limits.record) {
				decodeErr = errRetainCap
			} else {
				event, order, err := decodeEvent(part[:len(part)-1], identity, s.expected)
				if err != nil {
					decodeErr = err
				} else if event.Seq != summary.count+1 || order != 0 && order != summary.sourceCount+1 {
					decodeErr = errRetainSourceBinding
				} else {
					summary.count++
					summary.stage = event.Stage
					if order != 0 {
						summary.sourceCount = order
					}
					if summary.primary == 0 && retainEventActionable(event) {
						summary.primary = event.Seq
					}
					if visit != nil {
						visit(event)
					}
				}
			}
		}
		lineBytes, fragmented = 0, false
	}
	closeErr := s.closeFile(file, "events.jsonl", "read_input")
	if readErr != nil {
		return summary, errors.Join(readErr, closeErr)
	}
	if closeErr != nil {
		return summary, closeErr
	}
	if lines > int64(limits.events) {
		return summary, errRetainCap
	}
	if decodeErr != nil {
		return summary, decodeErr
	}
	return summary, nil
}

func (s *retainStore) appendEvent(e retainEvent) error {
	const validateShape = "BD-RETAIN-WRITE:retention:events:validate:incoming:shape"
	const validateBounds = "BD-RETAIN-WRITE:retention:events:validate:incoming:bounds"
	identity, err := s.identity()
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	journal, err := s.walkEvents(nil)
	if err != nil {
		if errors.Is(err, errRetainCap) {
			return retainLeaf(validateBounds, err)
		}
		if errors.Is(err, errRetainIdentity) {
			return retainLeaf(retainRootLeaf(err), err)
		}
		return retainLeaf(validateShape, err)
	}
	return s.appendEventAfter(e, identity, &journal)
}

func (s *retainStore) appendEventAfter(e retainEvent, identity retainIdentity, journal *retainJournalSummary) error {
	const validateShape = "BD-RETAIN-WRITE:retention:events:validate:incoming:shape"
	const validateBounds = "BD-RETAIN-WRITE:retention:events:validate:incoming:bounds"
	const appendWrite = "BD-RETAIN-WRITE:retention:events:append:complete_record:write"
	const appendStatus = "BD-RETAIN-WRITE:retention:events:append:complete_record:status"
	const eventsSync = "BD-RETAIN-SYNC:retention:events:sync:committed_prefix:sync"
	if journal.incomplete {
		return retainLeaf(appendWrite, errRetainTorn)
	}
	e.Seq = journal.count + 1
	if journal.count >= int64(s.expected.capacities().events) {
		return retainLeaf(validateBounds, errRetainCap)
	}
	data, err := json.Marshal(e)
	if err != nil {
		return retainLeaf(validateShape, err)
	}
	if len(data)+1 > s.expected.capacities().record {
		return retainLeaf(validateBounds, errRetainCap)
	}
	line := append(data, '\n')
	order, err := e.valid(identity, s.expected)
	if err != nil {
		return retainLeaf(validateShape, err)
	}
	if order != 0 && order != journal.sourceCount+1 {
		return retainLeaf(validateShape, errRetainSourceBinding)
	}
	info, err := s.statFile("events.jsonl")
	if err != nil {
		return retainLeaf(appendWrite, err)
	}
	if info.Size != journal.bytes {
		return retainLeaf(retainRootLeaf(errRetainIdentity), errRetainIdentity)
	}
	if info.Size+int64(len(line)) > int64(s.expected.capacities().journal) {
		return retainLeaf(validateBounds, errRetainCap)
	}
	f, err := s.openFile("events.jsonl", syscall.O_WRONLY|syscall.O_APPEND)
	if err != nil {
		return retainLeaf(appendWrite, err)
	}
	_, werr := s.write(f, line)
	if werr != nil {
		if errors.Is(werr, errRetainDeadline) {
			werr = retainLeaf(appendStatus, werr)
		} else {
			werr = retainLeaf(appendWrite, werr)
		}
	} else {
		if err := s.owner.releaseReady(s.owner.budget); err != nil {
			return err
		}
		werr = s.ops.sync(f)
		if werr != nil {
			werr = retainLeaf(eventsSync, werr)
		}
	}
	if err := errors.Join(werr, s.closeFile(f, "events.jsonl", "written_artifact")); err != nil {
		return err
	}
	journal.count++
	journal.bytes += int64(len(line))
	journal.stage = e.Stage
	if order != 0 {
		journal.sourceCount = order
	}
	if journal.primary == 0 && retainEventActionable(e) {
		journal.primary = e.Seq
	}
	return nil
}

func (h *retainHeldInput) initRetention(dir string, id retainIdentity) (result error) {
	const identityWrite = "BD-ARTIFACT:prepare:diagnostics:initialize:identity:write"
	const identitySync = "BD-ARTIFACT:prepare:diagnostics:initialize:identity:sync"
	const terminalWrite = "BD-ARTIFACT:prepare:diagnostics:initialize:terminal:write"
	const terminalSync = "BD-ARTIFACT:prepare:diagnostics:initialize:terminal:sync"
	const partCreate = "BD-RETAIN-FINAL:retention:terminal:create:private_part:write"
	const partIdentity = "BD-RETAIN-FINAL:retention:terminal:create:private_part:identity"
	if err := id.valid(); err != nil {
		return retainLeaf(identityWrite, err)
	}
	if err := h.owner.expected.matches(id); err != nil {
		return err
	}
	s, err := h.openRetainStore(dir)
	if err != nil {
		return retainLeaf(retainInitOpenLeaf, err)
	}
	defer func() { result = errors.Join(result, s.close()) }()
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

func (h *retainHeldInput) appendRetention(dir string, e retainEvent, environ []string) (result error) {
	if len(e.OriginalSource) != 0 {
		return retainLeaf("BD-RETAIN-WRITE:retention:events:validate:incoming:shape", errRetainSourceShape)
	}
	s, err := h.openRetainStore(dir)
	if err != nil {
		return retainLeaf(retainOpenLeaf(err), err)
	}
	defer func() { result = errors.Join(result, s.close()) }()
	id, err := s.identity()
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	terminal, _, err := s.terminal()
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	if terminal.State != "in_flight" {
		return retainLeaf("BD-RETAIN-WRITE:retention:events:validate:incoming:shape", errRetainIdentity)
	}
	e.Attempt = id.Attempt
	e.Reason = safeRetainReason(e.Reason, environ)
	return s.appendEvent(e)
}

func (h *retainHeldInput) finalizeRetention(dir string, t retainTerminal) (result error) {
	s, err := h.openRetainStore(dir)
	if err != nil {
		return retainLeaf(retainOpenLeaf(err), err)
	}
	defer func() { result = errors.Join(result, s.close()) }()
	return s.finalize(t)
}

func (s *retainStore) finalize(t retainTerminal) error {
	const finalCreate = "BD-RETAIN-FINAL:retention:terminal:create:private_part:write"
	const finalIdentity = "BD-RETAIN-FINAL:retention:terminal:create:private_part:identity"
	const finalWrite = "BD-RETAIN-FINAL:retention:terminal:write:complete_snapshot:write"
	const finalBounds = "BD-RETAIN-FINAL:retention:terminal:write:complete_snapshot:bounds"
	const finalSync = "BD-RETAIN-SYNC:retention:terminal:sync:staged_file:sync"
	const finalRename = "BD-RETAIN-FINAL:retention:terminal:rename:snapshot:status"
	const finalUnlink = "BD-RETAIN-FINAL:retention:terminal:unlink:pending_predecessor:status"
	const finalDirSync = "BD-RETAIN-SYNC:retention:diagnostics:sync:directory:sync"
	const finalRelation = "BD-RETAIN-FINAL:retention:terminal:validate:final_relation:identity"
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
	journal, relation, err := s.selectTerminal(&t, id, true)
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	if relation != nil {
		return retainLeaf(finalRelation, relation)
	}
	if journal.incomplete {
		t.ArtifactState = "incomplete"
	}
	if string(old.Primary) != `"none"` && !bytes.Equal(old.Primary, t.Primary) {
		return retainLeaf(finalRelation, errors.New("primary immutable"))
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
	data := encodeJSON(t)
	if _, err := decodeTerminal(data, id, s.expected); err != nil {
		if errors.Is(err, errRetainCap) {
			return retainLeaf(finalBounds, err)
		}
		return retainLeaf(finalRelation, err)
	}
	return s.exchangeTerminal("terminal.json", data, t.State == "in_flight", oldRaw, retainLeaves{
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
	Schema          int64             `json:"schema"`
	Attempt         string            `json:"attempt"`
	Run             string            `json:"run"`
	Image           string            `json:"image"`
	Inputs          string            `json:"inputs"`
	Protocol        string            `json:"protocol"`
	Fixture         string            `json:"fixture"`
	Build           string            `json:"build"`
	State           string            `json:"state"`
	Stage           string            `json:"stage"`
	Operation       int64             `json:"operation"`
	Completed       int64             `json:"completed"`
	ChildExit       exitValue         `json:"child_exit"`
	Failure         json.RawMessage   `json:"failure"`
	OriginalSources []json.RawMessage `json:"original_sources"`
	SourcePrimary   int64             `json:"source_primary"`
}

var retainDiagnosticKeys = []string{"schema", "attempt", "run", "image", "inputs", "protocol", "fixture", "build",
	"state", "stage", "operation", "completed", "child_exit", "failure", "original_sources", "source_primary"}

// acceptDiagnostic admits a complete custody snapshot before publishing any
// source event. Previously committed occurrences must remain its exact prefix.
func (h *retainHeldInput) acceptDiagnostic(dir string, data []byte, childExit int64, environ []string) (idResult string, result error) {
	expected := h.owner.expected
	refuse := func(check string) error {
		return retainLeaf("BD-CHILD-DIAG:diagnostic:child_envelope:validate:canonical:"+check, errRetainIdentity)
	}
	s, err := h.openRetainStore(dir)
	if err != nil {
		return "", retainLeaf(retainOpenLeaf(err), err)
	}
	defer func() { result = errors.Join(result, s.close()) }()
	id, err := s.identity()
	if err != nil {
		return "", retainLeaf(retainRootLeaf(err), err)
	}
	if len(data) > expected.capacities().checkpoint || childExit < 0 || childExit > 255 {
		return "", refuse("shape")
	}
	var diagnostic retainDiagnostic
	if _, err := decodeStrictObject(data, retainDiagnosticKeys); err != nil {
		return "", refuse("shape")
	}
	if err := json.Unmarshal(data, &diagnostic); err != nil {
		return "", refuse("shape")
	}
	if diagnostic.Schema != retainSchema || !validRetainRun(diagnostic.Run) ||
		!validLowerHex(diagnostic.Attempt, 32) || !validRetainImage(diagnostic.Image) ||
		!validLowerHex(diagnostic.Inputs, 64) || !validLowerHex(diagnostic.Protocol, 64) ||
		!validLowerHex(diagnostic.Fixture, 64) || !validLowerHex(diagnostic.Build, 64) ||
		!retentionStages[diagnostic.Stage] || diagnostic.Operation < 0 || diagnostic.Operation > retainMaxOperation ||
		diagnostic.Completed < 0 || diagnostic.Completed > retainMaxOperation ||
		diagnostic.OriginalSources == nil || len(diagnostic.OriginalSources) > expected.capacities().events ||
		diagnostic.SourcePrimary < 0 || diagnostic.SourcePrimary > int64(expected.capacities().events) {
		return "", refuse("shape")
	}
	switch diagnostic.State {
	case "in_flight", "failed", "complete":
	default:
		return "", refuse("shape")
	}
	if diagnostic.Attempt != id.Attempt || diagnostic.Run != id.Run || diagnostic.Image != id.Image ||
		diagnostic.Inputs != id.Inputs || diagnostic.Protocol != id.Protocol ||
		diagnostic.Fixture != id.Fixture || diagnostic.Build != id.Build {
		return "", refuse("identity")
	}
	if len(diagnostic.OriginalSources) != 0 && diagnostic.State == "complete" {
		return "", refuse("identity")
	}
	terminal, _, err := s.terminal()
	if err != nil {
		return "", retainLeaf(retainRootLeaf(err), err)
	}
	if terminal.State != "in_flight" {
		return "", refuse("identity")
	}
	committed := 0
	var committedErr error
	journal, err := s.walkEvents(func(event retainEvent) {
		if len(event.OriginalSource) == 0 || committedErr != nil {
			return
		}
		if committed >= len(diagnostic.OriginalSources) {
			committedErr = refuse("identity")
			return
		}
		occurrence, source, err := decodeRetainSourceOccurrence(diagnostic.OriginalSources[committed], id, expected)
		if err != nil {
			check := "shape"
			if errors.Is(err, errRetainSourceBinding) {
				check = "identity"
			}
			committedErr = refuse(check)
			return
		}
		source.redact(environ)
		occurrence.Source = encodeJSON(source)
		if !bytes.Equal(encodeJSON(occurrence), event.OriginalSource) {
			committedErr = refuse("identity")
			return
		}
		committed++
	})
	if err != nil {
		return "", retainLeaf(retainRootLeaf(err), err)
	}
	if journal.incomplete {
		return "", refuse("shape")
	}
	if committedErr != nil {
		return "", committedErr
	}
	if int64(committed) != journal.sourceCount {
		return "", refuse("identity")
	}
	journalBytes := journal.bytes
	var primary int64
	var primaryFailure retainFailure
	pendingCount := int64(len(diagnostic.OriginalSources) - committed)
	for index, raw := range diagnostic.OriginalSources {
		occurrence, source, err := decodeRetainSourceOccurrence(raw, id, expected)
		if err != nil {
			if errors.Is(err, errRetainSourceBinding) {
				return "", refuse("identity")
			}
			return "", refuse("shape")
		}
		if occurrence.SourceOrder != int64(index+1) {
			return "", refuse("identity")
		}
		if primary == 0 && (source.Outcome == "failed" || source.Outcome == "interrupted") {
			primary, primaryFailure = occurrence.SourceOrder, source.Failure
		}
		if index < committed {
			continue
		}
		source.redact(environ)
		occurrence.Source = encodeJSON(source)
		event := retainSourceEvent(id.Attempt, journal.count+int64(index-committed)+1, occurrence, source)
		if _, err := event.valid(id, expected); err != nil {
			return "", refuse("shape")
		}
		size := len(encodeJSON(event)) + 1
		if size > expected.capacities().record {
			return "", refuse("shape")
		}
		journalBytes += int64(size)
	}
	if diagnostic.SourcePrimary != primary {
		return "", refuse("identity")
	}
	if primary == 0 {
		if string(diagnostic.Failure) != `"none"` {
			return "", refuse("identity")
		}
		idResult = "none"
	} else {
		var failure retainFailure
		if _, err := decodeStrictObject(diagnostic.Failure, []string{"boundary_id", "stage", "resource",
			"emitter", "predicate", "check", "reason"}); err != nil {
			return "", refuse("shape")
		}
		if json.Unmarshal(diagnostic.Failure, &failure) != nil {
			return "", refuse("shape")
		}
		if err := failure.valid(); err != nil {
			if errors.Is(err, errRetainSourceBinding) {
				return "", refuse("identity")
			}
			return "", refuse("shape")
		}
		if failure.Reason != primaryFailure.Reason {
			return "", refuse("shape")
		}
		if failure != primaryFailure {
			return "", refuse("identity")
		}
		idResult = primaryFailure.BoundaryID
	}
	if journal.count+pendingCount > int64(expected.capacities().events) || journalBytes > int64(expected.capacities().journal) {
		return "", refuse("shape")
	}
	for index := committed; index < len(diagnostic.OriginalSources); index++ {
		occurrence, source, err := decodeRetainSourceOccurrence(diagnostic.OriginalSources[index], id, expected)
		if err != nil {
			if errors.Is(err, errRetainSourceBinding) {
				return "", refuse("identity")
			}
			return "", refuse("shape")
		}
		source.redact(environ)
		occurrence.Source = encodeJSON(source)
		event := retainSourceEvent(id.Attempt, journal.count+1, occurrence, source)
		if err := s.appendEventAfter(event, id, &journal); err != nil {
			return "", err
		}
	}
	return idResult, nil
}

func retainSourceEvent(attempt string, sequence int64, occurrence retainSourceOccurrence, source retainSourceRecord) retainEvent {
	failure := source.Failure
	return retainEvent{Schema: retainSchema, Attempt: attempt, Seq: sequence,
		BoundaryID: failure.BoundaryID, Stage: failure.Stage, Resource: failure.Resource,
		Emitter: failure.Emitter, Predicate: failure.Predicate, Check: failure.Check,
		Family: source.Family, Outcome: source.Outcome, OriginalExit: source.OriginalExit,
		ProducerExit: source.ProducerExit, SinkExit: source.SinkExit, Observation: source.Observation,
		Operation: source.Operation, Completed: source.Completed, Reason: failure.Reason,
		OriginalSource: encodeJSON(occurrence)}
}

func retainExpectedIngress(args, environ []string) (retainExpectedPublication, error) {
	notApplicable := retainExpectedPublication{kind: retainExpectedNotApplicable}
	if len(args) == 0 {
		return notApplicable, nil
	}
	switch args[0] {
	case "owner-input", "native-bootstrap", "leaves", "check":
		// Capture validates the declaration before forwarding, without opening acquisition evidence.
		return notApplicable, nil
	case "launch", "inventory", "purge":
		if len(args) < 4 {
			return retainExpectedPublication{}, retainLeaf(
				"BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", errRetainIdentity)
		}
		owner, err := parseRetainOwnerInput([]byte(args[3]))
		return owner.expected, err
	case "profile", "context", "placement", "custody", "create", "gate", "settle", "q", "q-write", "q-observe":
		if len(args) < 4 {
			return retainExpectedPublication{}, retainLeaf(
				"BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", errRetainIdentity)
		}
		launch, err := parseRetainLaunch(args[3])
		if err != nil {
			return retainExpectedPublication{}, retainLeaf(
				"BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", err)
		}
		if launch.purpose == "prepare" {
			for _, entry := range environ {
				if strings.HasPrefix(entry, "BOXSET_BENCH_ORIGINAL_CONTEXT7=") {
					return retainExpectedPublication{}, retainLeaf(
						"BD-AUTHORITY:prepare:context:validate:original_record:shape", errRetainIdentity)
				}
			}
			return notApplicable, nil
		}
		return retainExpectedEnvironment(environ)
	case "init", "event", "diagnostic", "recount", "terminal", "q-source1":
		return retainExpectedEnvironment(environ)
	default:
		return notApplicable, nil
	}
}

func retainIngressFailure(args, environ []string, stderr io.Writer, failure error) int {
	var d, r string
	if len(args) >= 3 && args[0] != "init" && args[0] != "event" &&
		args[0] != "diagnostic" && args[0] != "recount" && args[0] != "terminal" && args[0] != "q-source1" {
		d, r = args[1], args[2]
	} else {
		count := 0
		for _, entry := range environ {
			if pair, ok := strings.CutPrefix(entry, retainBudgetEnv+"="); ok {
				d, r, _ = strings.Cut(pair, ":")
				count++
			}
		}
		if count != 1 {
			return 1
		}
	}
	budget, err := newRetainBudget(d, r, clockGettime)
	if err != nil {
		return 1
	}
	held := &retainHeldInput{ops: realRetainOps(), stderr: stderr}
	return held.finish(retainSettled, budget, failure)
}

// runRetain is the specialized -bench-retain protocol. It refuses an unknown
// action, a missing flag or any tuple the finite map does not contain.
func runRetain(args []string, environ []string, stdin io.Reader, stdout, stderr io.Writer) int {
	expected, err := retainExpectedIngress(args, environ)
	if err != nil {
		return retainIngressFailure(args, environ, stderr, err)
	}
	return runRetainWithOps(args, environ, stdin, stdout, stderr, realRetainOps(), "", expected)
}

func runRetainWithOps(args []string, environ []string, stdin io.Reader, stdout io.Writer, stderr io.Writer,
	ops retainOps, nativeSHA256 string, expected retainExpectedPublication) int {
	if len(args) == 0 {
		_, _ = fmt.Fprintln(stderr, "retention: usage") // the exit status is the report
		return exitUsage
	}
	action := args[0]
	var record *retainHeldInput
	switch action {
	case "init", "event", "diagnostic", "recount", "terminal":
		if err := expected.matches(expected.identity); err != nil {
			return retainIngressFailure(args, environ, stderr, err)
		}
		d, r, err := retainEnvironmentPair(environ)
		if err != nil {
			return retainIngressFailure(args, environ, stderr, err)
		}
		budget, err := newRetainBudget(d, r, clockGettime)
		if err != nil {
			return 1
		}
		record = &retainHeldInput{ops: ops, stdin: stdin, stdout: stdout, stderr: stderr, budget: budget,
			owner: retainOwnerInput{expected: expected, context: expected.context}}
	}
	switch action {
	case "native-bootstrap":
		return retainNativeBootstrap(args[1:], environ, stdin, ops)
	case "inventory":
		return retainInventory(args[1:], stdin, stdout, stderr, ops, expected)
	case "purge":
		return retainPurge(args[1:], stdin, stderr, ops, expected)
	case "custody":
		return retainCustodyAction(args[1:], environ, stdin, stderr, ops, expected)
	case "placement":
		return retainPlacementAction(args[1:], environ, stdout, stderr, ops, expected)
	case "q-write":
		return retainQWriteAction(args[1:], environ, stdin, stdout, stderr, ops, expected)
	case "launch":
		if len(args) < 6 || args[4] != "--" {
			_ = reportRetainFailure(stderr, retainLeaf("BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", errRetainIdentity)) // the exit status is the report
			return 1
		}
		budget, err := newRetainBudget(args[1], args[2], clockGettime)
		if err != nil {
			_ = reportRetainFailure(stderr, retainLeaf("BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", err)) // the exit status is the report
			return 1
		}
		held := &retainHeldInput{ops: ops, stdin: stdin, stdout: stdout, stderr: stderr}
		held.owner, err = parseRetainOwnerInput([]byte(args[3]))
		if err != nil {
			return held.finish(retainSettled, budget, retainLeaf(
				"BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", err))
		}
		if held.owner.expected != expected {
			return held.finish(retainSettled, budget, retainLeaf(
				"BD-AUTHORITY:prepare:context:validate:actual_binding:identity", errRetainIdentity))
		}
		disposition, err := constructRetainInput(held, budget)
		if err != nil || disposition != retainSettled {
			return held.finish(disposition, budget, err)
		}
		disposition, err = retainLaunchRunner(held, budget, args[1], args[2], args[5:], environ, stdout, stderr)
		return held.finish(disposition, budget, err)
	case "profile":
		held := &retainHeldInput{ops: ops, borrowed: true, stdout: stdout, stderr: stderr}
		budget, disposition, err := retainHelperInput(held, args[1:], environ, expected)
		if budget == nil {
			_ = reportRetainFailure(stderr, err) // the exit status is the report
			return 1
		}
		if err != nil || disposition != retainSettled {
			return held.finish(disposition, budget, err)
		}
		launch := held.owner.launch
		disposition, output := held.perform(retainOutput, budget, true, func() retainActionResult {
			return retainActionResult{err: retainCompleteWrite(stdout,
				[]byte("profile1:"+launch.manifest+":"+launch.epoch+":"+launch.roots+"\n"))}
		})
		return held.finish(disposition, budget, output.err)
	case "owner-input":
		if len(args) != 3 {
			_ = reportRetainFailure(stderr, retainLeaf("BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", errRetainIdentity)) // the exit status is the report
			return exitUsage
		}
		budget, err := newRetainBudget(args[1], args[2], clockGettime)
		if err != nil {
			_ = reportRetainFailure(stderr, retainLeaf("BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", err)) // the exit status is the report
			return 1
		}
		held := &retainHeldInput{ops: ops, stdin: stdin, stdout: stdout, stderr: stderr}
		data, disposition, err := held.readInput(65536, budget)
		if err != nil || disposition != retainSettled {
			return held.finish(disposition, budget, retainLeaf(
				"BD-AUTHORITY:prepare:owner_input:read:bounded_record:read", err))
		}
		held.owner, err = parseRetainOwnerInput(data)
		if err != nil {
			return held.finish(retainSettled, budget, retainLeaf(
				"BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", err))
		}
		disposition, output := held.perform(retainOutput, budget, true, func() retainActionResult {
			return retainActionResult{err: retainCheckedOutput(held, budget, stdout, data,
				"BD-AUTHORITY:prepare:owner_input:write:validated_record:write",
				"BD-AUTHORITY:prepare:owner_input:close:validated_record:status")}
		})
		return held.finish(disposition, budget, output.err)
	case "context":
		if len(args) != 6 {
			_ = reportRetainFailure(stderr, retainLeaf("BD-AUTHORITY:prepare:budget:validate:helper_pair:shape", errRetainIdentity)) // the exit status is the report
			return 1
		}
		budget, err := newRetainBudget(args[1], args[2], clockGettime)
		if err != nil {
			_ = reportRetainFailure(stderr, retainLeaf("BD-AUTHORITY:prepare:budget:validate:helper_pair:shape", err)) // the exit status is the report
			return 1
		}
		held := &retainHeldInput{ops: ops, borrowed: true, stderr: stderr}
		if err := retainOriginalPair(environ, args[1], args[2]); err != nil {
			return held.finish(retainSettled, budget, err)
		}
		held.owner.launch, err = parseRetainLaunch(args[3])
		if err != nil || held.owner.launch.purpose != "acquire" {
			return held.finish(retainSettled, budget, retainLeaf(
				"BD-AUTHORITY:prepare:context:validate:original_record:shape", errRetainIdentity))
		}
		original, err := retainExpectedEnvironment(environ)
		if err != nil {
			return held.finish(retainSettled, budget, err)
		}
		if original != expected {
			return held.finish(retainSettled, budget, retainLeaf(
				"BD-AUTHORITY:prepare:context:validate:actual_binding:identity", errRetainIdentity))
		}
		if args[4] != expected.raw {
			if _, err := parseRetainExpectedPublication(args[4]); err != nil {
				return held.finish(retainSettled, budget, err)
			}
			return held.finish(retainSettled, budget, retainLeaf(
				"BD-AUTHORITY:prepare:context:validate:actual_binding:identity", errRetainIdentity))
		}
		held.owner.expected, held.owner.context = expected, expected.context
		err = retainCompareContext(held.owner.launch, args[4], args[5])
		return held.finish(retainSettled, budget, err)
	case "leaves":
		if len(args) != 1 {
			return exitUsage
		}
		for _, l := range retentionTable {
			_, _ = fmt.Fprintf(stdout, "%s\t%s\n", l.ID(), l.Decision) // the exit status is the report
		}
		for _, l := range retentionLibraryTable {
			_, _ = fmt.Fprintf(stdout, "%s\t%s\n", l.ID(), l.Decision)
		}
		for _, l := range retentionWantedTable {
			_, _ = fmt.Fprintf(stdout, "%s\t%s\n", l.ID(), l.Decision)
		}
		for _, l := range retentionAnimeTable {
			_, _ = fmt.Fprintf(stdout, "%s\t%s\n", l.ID(), l.Decision)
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
		return record.recordAction(func() error { return record.initRetention(*dir, id) })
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
			OriginalExit: exitValue{Value: *original}, ProducerExit: pe, SinkExit: se, Observation: *observation,
			Operation: *operation, Completed: *completed, Reason: *reason}
		if e.Family == "observation_auto" {
			e.Family = "observation"
			e.Outcome = retainObservationOutcome(e.BoundaryID, e.Check, e.Outcome)
		}
		return record.recordAction(func() error { return record.appendRetention(*dir, e, environ) })
	case "recount":
		fs := newRetainFlags("recount")
		dir := fs.String("dir", "", "diagnostic directory")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 {
			return exitUsage
		}
		return record.recordAction(func() error {
			count, primary, stage, err := record.recountRetention(*dir)
			if err != nil {
				return err
			}
			return retainCompleteWrite(retainAdmittedWriter{record, record.budget, stdout},
				[]byte(fmt.Sprintf("%d %s %s\n", count, primary, stage)))
		})
	case "diagnostic":
		fs := newRetainFlags("diagnostic")
		dir := fs.String("dir", "", "diagnostic directory")
		childExit := fs.Int64("child-exit", 0, "observed child exit")
		if fs.Parse(args[1:]) != nil || fs.NArg() != 0 || *dir == "" || *childExit < 0 || *childExit > 255 {
			return exitUsage
		}
		data, disposition, err := record.readInput(int64(expected.capacities().checkpoint), record.budget)
		if err != nil || disposition != retainSettled || len(data) > expected.capacities().checkpoint {
			if err == nil {
				err = errRetainCap
			}
			return record.finish(disposition, record.budget, retainLeaf(
				"BD-CHILD-DIAG:diagnostic:child_envelope:validate:canonical:shape", err))
		}
		return record.recordAction(func() error {
			leafID, err := record.acceptDiagnostic(*dir, data, *childExit, environ)
			if err != nil {
				return err
			}
			return retainCompleteWrite(retainAdmittedWriter{record, record.budget, stdout}, []byte(leafID+"\n"))
		})
	case "terminal":
		fs := newRetainFlags("terminal")
		dir := fs.String("dir", "", "diagnostic directory")
		state := fs.String("state", "", "terminal state")
		generation := fs.Int64("generation", -1, "generation")
		primary := fs.String("primary", "none", "primary event sequence or none")
		cleanup := fs.String("cleanup", "", "distinct comma-separated cleanup event sequences")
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
		var primarySequence int64
		if *primary != "none" {
			primarySequence, err = retainSequence(*primary)
			if err != nil {
				return exitUsage
			}
		}
		var cleanupSequences []int64
		seen := make(map[int64]bool)
		if *cleanup != "" {
			for _, value := range strings.Split(*cleanup, ",") {
				sequence, err := retainSequence(value)
				if err != nil || seen[sequence] || len(cleanupSequences) >= 64 {
					return exitUsage
				}
				seen[sequence] = true
				cleanupSequences = append(cleanupSequences, sequence)
			}
		}
		return record.recordAction(func() (result error) {
			s, err := record.openRetainStore(*dir)
			if err != nil {
				return retainLeaf(retainOpenLeaf(err), err)
			}
			defer func() { result = errors.Join(result, s.close()) }()
			identity, err := s.identity()
			if err != nil {
				return retainLeaf(retainRootLeaf(err), err)
			}
			if primarySequence != 0 {
				t.Primary = mapPrimary(identity.Attempt, primarySequence)
			}
			for _, sequence := range cleanupSequences {
				t.Cleanup = append(t.Cleanup, mapPrimary(identity.Attempt, sequence))
			}
			return s.finalize(t)
		})
	default:
		_, _ = fmt.Fprintln(stderr, "retention: usage") // the exit status is the report
		return exitUsage
	}
}

type retainEventReference struct {
	Attempt string `json:"attempt"`
	Seq     int64  `json:"seq"`
}

func mapPrimary(attempt string, sequence int64) json.RawMessage {
	return encodeJSON(retainEventReference{Attempt: attempt, Seq: sequence})
}

func retainSequence(value string) (int64, error) {
	sequence, err := strconv.ParseInt(value, 10, 64)
	if err != nil || sequence < 1 || sequence > retainMaxEvents || strconv.FormatInt(sequence, 10) != value {
		return 0, errRetainIdentity
	}
	return sequence, nil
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

const retainBudgetEnv = "BOXSET_BENCH_ORIGINAL_BUDGET_CS"

type retainBudget struct {
	deadline, cap, end, phaseEnd, previous int64
	clock                                  func() (int64, int64, error)
	mu                                     sync.Mutex
}

func retainDecimal(s string) (int64, error) {
	if len(s) == 0 || len(s) > 11 || s[0] < '1' || s[0] > '9' {
		return 0, errors.New("decimal")
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("decimal")
		}
	}
	return strconv.ParseInt(s, 10, 64)
}

func (b *retainBudget) readClock() (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	sec, nsec, err := b.clock()
	if err != nil {
		return 0, retainLeaf("BD-AUTHORITY:prepare:budget:read:monotonic_clock:read", err)
	}
	if sec < 0 || sec > 999999999 || nsec < 0 || nsec >= 1000000000 {
		return 0, retainLeaf("BD-AUTHORITY:prepare:budget:validate:monotonic_clock:bounds", errors.New("clock range"))
	}
	n := sec*1000000000 + nsec
	if n < b.previous {
		return 0, retainLeaf("BD-AUTHORITY:prepare:budget:observe:monotonic_order:identity", errors.New("clock order"))
	}
	b.previous = n
	return n, nil
}

func (b *retainBudget) now() (int64, error) {
	n, err := b.readClock()
	return n / 10000000, err
}

func newRetainBudget(d, r string, clock func() (int64, int64, error)) (*retainBudget, error) {
	deadline, err := retainDecimal(d)
	if err != nil {
		return nil, err
	}
	cap, err := retainDecimal(r)
	if err != nil {
		return nil, err
	}
	b := &retainBudget{deadline: deadline, cap: cap, previous: -1, clock: clock}
	n, err := b.now()
	if err != nil {
		return nil, err
	}
	if n >= deadline {
		return nil, retainLeaf("BD-AUTHORITY:prepare:budget:check:original_lifetime:status", errRetainDeadline)
	}
	b.end = deadline
	if cap < deadline-n {
		b.end = n + cap
	}
	b.phaseEnd = b.end
	if b.phaseEnd-n > 500 {
		b.phaseEnd = n + 500
	}
	return b, nil
}

func (b *retainBudget) remaining(phase bool) (time.Duration, error) {
	n, err := b.readClock()
	if err != nil {
		return 0, err
	}
	end := b.end
	if phase {
		end = b.phaseEnd
	}
	if n >= end*10000000 {
		return 0, retainLeaf("BD-AUTHORITY:prepare:budget:check:original_lifetime:status", errRetainDeadline)
	}
	return time.Duration(end*10000000 - n), nil
}

func (b *retainBudget) timeLimit(phase bool) (time.Time, error) {
	base := time.Now()
	left, err := b.remaining(phase)
	return base.Add(left), err
}

func (h *retainHeldInput) bindQCall(call retainQCall, budget *retainBudget, allowance int64, pipeline bool) error {
	if budget == nil || call.raw == "" || h.qCall.raw != "" ||
		h.budget != nil && h.budget != budget || allowance <= 0 {
		return retainQCallError(errRetainIdentity)
	}
	h.budget, h.qCall = budget, call
	parentEnd := budget.end
	if call.end <= uint64(budget.end) {
		budget.end = int64(call.end)
		budget.phaseEnd = min(budget.phaseEnd, budget.end)
	}
	now, err := budget.now()
	if err != nil {
		return err
	}
	allowed := uint64(min(allowance, budget.cap))
	if call.source.start > uint64(now) || call.source.allowance != allowed ||
		call.end <= call.source.start || call.end > uint64(budget.deadline) || call.end > uint64(parentEnd) ||
		call.end > call.source.start+allowed {
		return retainQCallError(errRetainIdentity)
	}
	if _, err := budget.remaining(false); err != nil {
		h.freeze()
		return err
	}
	h.qPipeline = pipeline
	return nil
}

type retainLaunch struct {
	raw, purpose, checker, runner, manifest, epoch, owner, exclusion string
	host, roots, source, role, slot, run, attempt, origin            string
}

func retainOwnerToken(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

func parseRetainLaunch(raw string) (retainLaunch, error) {
	var l retainLaunch
	if len(raw) == 0 || len(raw) > 4096 {
		return l, errors.New("launch size")
	}
	p := strings.Split(raw, ":")
	if len(p) != 16 || p[0] != "launch1" {
		return l, errors.New("launch shape")
	}
	for _, value := range p {
		if value == "" {
			return l, errors.New("launch token")
		}
		for i := range len(value) {
			if value[i] < 33 || value[i] > 126 {
				return l, errors.New("launch token")
			}
		}
	}
	l = retainLaunch{raw, p[1], p[2], p[3], p[4], p[5], p[6], p[7], p[8], p[9], p[10], p[11], p[12], p[13], p[14], p[15]}
	for _, digest := range []string{l.checker, l.runner, l.manifest, l.exclusion, l.host, l.roots, l.source} {
		if !validLowerHex(digest, 64) {
			return retainLaunch{}, errors.New("launch digest")
		}
	}
	if !retainOwnerToken(l.epoch) || !retainOwnerToken(l.owner) || !retainOwnerToken(l.slot) ||
		!validRetainRun(l.run) || !validLowerHex(l.attempt, 32) || !validLowerHex(l.origin, 32) {
		return retainLaunch{}, errors.New("launch identity")
	}
	if l.purpose == "prepare" {
		if l.role != "Q" || l.slot != "preparation" {
			return retainLaunch{}, errors.New("preparation scope")
		}
	} else if l.purpose != "acquire" || len(l.role) != 2 || l.role[0] != 'W' || l.role[1] < '1' || l.role[1] > '7' {
		return retainLaunch{}, errors.New("acquisition scope")
	}
	return l, nil
}

type retainExpectedKind uint8

const (
	retainExpectedNotApplicable retainExpectedKind = iota + 1
	retainExpectedAcquire
)

type retainPublicationKind uint8

const (
	retainPublicationAbsent retainPublicationKind = iota + 1
	retainPublicationPresent
)

type retainExpectedPublication struct {
	kind            retainExpectedKind
	publicationKind retainPublicationKind
	raw, context    string
	identity        retainIdentity
	publication     [5]string
}

func parseRetainExpectedPublication(raw string) (retainExpectedPublication, error) {
	var expected retainExpectedPublication
	malformed := func(err error) (retainExpectedPublication, error) {
		return retainExpectedPublication{}, retainLeaf(
			"BD-AUTHORITY:prepare:context:validate:original_record:shape", err)
	}
	if len(raw) == 0 || len(raw) > 1024 || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\r\n") {
		return malformed(errRetainIdentity)
	}
	pair, err := retainQTuple(json.RawMessage(raw), 2)
	if err != nil || json.Unmarshal(pair[0], &expected.context) != nil {
		return malformed(errRetainIdentity)
	}
	var projection retainIdentity
	if json.Unmarshal([]byte(expected.context), &projection) != nil {
		return malformed(errRetainIdentity)
	}
	expected.identity, err = retainContext(expected.context, retainLaunch{run: projection.Run, attempt: projection.Attempt})
	if err != nil {
		return malformed(err)
	}
	var publication any
	if string(pair[1]) == "null" {
		expected.publicationKind = retainPublicationAbsent
	} else {
		var fields []string
		if json.Unmarshal(pair[1], &fields) != nil || len(fields) != 5 {
			return malformed(errRetainIdentity)
		}
		copy(expected.publication[:], fields)
		if !validRetainImage(fields[0]) {
			return malformed(errRetainIdentity)
		}
		for _, digest := range fields[1:] {
			if !validLowerHex(digest, 64) {
				return malformed(errRetainIdentity)
			}
		}
		expected.publicationKind = retainPublicationPresent
		publication = expected.publication
	}
	if !bytes.Equal([]byte(raw), encodeJSON([2]any{expected.context, publication})) {
		return malformed(errRetainIdentity)
	}
	expected.kind, expected.raw = retainExpectedAcquire, raw
	if expected.publicationKind == retainPublicationPresent &&
		(expected.publication != [5]string{expected.identity.Image, expected.identity.Inputs,
			expected.identity.Protocol, expected.identity.Fixture, expected.identity.Build} ||
			expected.identity.Protocol != "56f25580d210ddc76388c5f2bbe7c0953d0b87998f8ee69ad6c327fa4ac7f42b") {
		return retainExpectedPublication{}, retainLeaf(
			"BD-AUTHORITY:prepare:context:validate:publication_binding:identity", errRetainIdentity)
	}
	return expected, nil
}

func retainExpectedEnvironment(environ []string) (retainExpectedPublication, error) {
	var raw string
	count := 0
	for _, entry := range environ {
		if value, ok := strings.CutPrefix(entry, "BOXSET_BENCH_ORIGINAL_CONTEXT7="); ok {
			raw, count = value, count+1
		}
	}
	if count != 1 {
		return retainExpectedPublication{}, retainLeaf(
			"BD-AUTHORITY:prepare:context:validate:original_record:shape", errRetainIdentity)
	}
	return parseRetainExpectedPublication(raw)
}

func (expected retainExpectedPublication) m06() bool {
	return expected.kind == retainExpectedAcquire && expected.publicationKind == retainPublicationPresent
}

func (expected retainExpectedPublication) matches(identity retainIdentity) error {
	if expected.kind != retainExpectedAcquire ||
		(expected.publicationKind != retainPublicationAbsent && expected.publicationKind != retainPublicationPresent) {
		return retainLeaf("BD-AUTHORITY:prepare:context:validate:original_record:shape", errRetainIdentity)
	}
	if identity != expected.identity {
		return retainLeaf("BD-AUTHORITY:prepare:context:validate:actual_binding:identity", errRetainIdentity)
	}
	return nil
}

type retainCapacities struct {
	record, events, journal, checkpoint, terminal, snapshot, artifacts, memory, envelope int
}

func (expected retainExpectedPublication) capacities() retainCapacities {
	if expected.m06() {
		return retainCapacities{8192, 128, 1048576, 2097152, 1048576, 2097152, 8388608, 8388608, 974847}
	}
	return retainCapacities{retainMaxRecord, retainMaxEvents, retainMaxEventsBytes,
		retainMaxIdentity, retainMaxTerminal, retainMaxIdentity, 0, 0, 8192}
}

type retainOwnerInput struct {
	launch   retainLaunch
	manifest string
	roots    [11]string
	runner   string
	context  string
	expected retainExpectedPublication
	raw      string
}

func retainPrivatePath(path string) bool {
	if len(path) == 0 || len(path) > 4096 || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return false
	}
	for i := range len(path) {
		if path[i] < 32 || path[i] == 127 {
			return false
		}
	}
	return true
}

func parseRetainOwnerInput(data []byte) (retainOwnerInput, error) {
	var o retainOwnerInput
	if len(data) == 0 || len(data) > 65536 {
		return o, errors.New("owner size")
	}
	var fields []json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil || len(fields) != 6 {
		return o, errors.New("owner shape")
	}
	var kind, launch string
	if json.Unmarshal(fields[0], &kind) != nil || kind != "owner-input1" ||
		json.Unmarshal(fields[1], &launch) != nil || json.Unmarshal(fields[2], &o.manifest) != nil ||
		json.Unmarshal(fields[4], &o.runner) != nil {
		return o, errors.New("owner fields")
	}
	var roots []string
	if err := json.Unmarshal(fields[3], &roots); err != nil || len(roots) != len(o.roots) {
		return o, errors.New("owner roots")
	}
	copy(o.roots[:], roots)
	var err error
	o.launch, err = parseRetainLaunch(launch)
	if err != nil {
		return o, err
	}
	var context any
	if o.launch.purpose == "prepare" {
		if string(fields[5]) != "null" {
			return o, errors.New("preparation context")
		}
		o.expected.kind = retainExpectedNotApplicable
	} else {
		if len(fields[5]) == 0 || fields[5][0] != '[' {
			return o, errors.New("acquisition context")
		}
		o.expected, err = parseRetainExpectedPublication(string(fields[5]))
		if err != nil {
			return o, err
		}
		o.context = o.expected.context
		if _, err := retainContext(o.context, o.launch); err != nil {
			return o, retainLeaf("BD-AUTHORITY:prepare:context:validate:actual_binding:identity", err)
		}
		context = json.RawMessage(o.expected.raw)
	}
	for _, path := range append([]string{o.manifest, o.runner}, o.roots[:]...) {
		if !retainPrivatePath(path) {
			return o, errors.New("owner path")
		}
	}
	canonical := encodeJSON([]any{kind, launch, o.manifest, roots, o.runner, context})
	if !bytes.Equal(data, canonical) {
		return o, errors.New("owner canonical")
	}
	o.raw = string(data)
	return o, nil
}

type retainOwnerBinding struct {
	Record         string `json:"record"`
	ReservedBytes  string `json:"reserved_bytes"`
	ReservedInodes string `json:"reserved_inodes"`
	Exclusion      string `json:"exclusion"`
}

type retainHostBinding struct {
	Host   string    `json:"host"`
	Boot   string    `json:"boot"`
	Kernel string    `json:"kernel"`
	Mntns  string    `json:"mntns"`
	Root   [2]string `json:"root"`
}

type retainSourceBinding struct {
	Pins        []string           `json:"pins"`
	Artifacts   [][2]string        `json:"artifacts"`
	Exclusions  []string           `json:"exclusions"`
	NativeState retainNativeSource `json:"native_state"`
}

type retainNativeState struct {
	nofile syscall.Rlimit
	mask   uint64
	ignore uint64
}

type retainNativeSource struct {
	Restore  [4]string              `json:"restore"`
	Limits   [15][3]string          `json:"limits"`
	Variants [14][2]json.RawMessage `json:"variants"`
}

type retainNativeVariant struct {
	uids, gids                         [4]uint32
	groups                             []uint32
	caps                               [5]uint64
	nnp, seccomp, filters, personality uint64
	umask                              uint32
	affinity                           []uint32
	present                            bool
}

type retainOriginalNativeState struct {
	restore  retainNativeState
	limits   [16]syscall.Rlimit
	variants [14]retainNativeVariant
}

func decodeRetainNativeState(raw json.RawMessage) (retainOriginalNativeState, error) {
	var original retainOriginalNativeState
	var source retainNativeSource
	if len(raw) > 65536 || decodeRetainCanonical(raw, &source) != nil {
		return original, errRetainIdentity
	}
	restore, err := retainNativeValues(source.Restore)
	if err != nil {
		return original, err
	}
	original.restore = restore
	original.limits[7] = restore.nofile
	resources := [...]string{"0", "1", "2", "3", "4", "5", "6", "8", "9", "10", "11", "12", "13", "14", "15"}
	for i, row := range source.Limits {
		if row[0] != resources[i] {
			return original, errRetainIdentity
		}
		soft, err := retainUnsigned(row[1])
		if err != nil {
			return original, err
		}
		hard, err := retainUnsigned(row[2])
		if err != nil || soft > hard {
			return original, errRetainIdentity
		}
		resource := i
		if resource >= 7 {
			resource++
		}
		original.limits[resource] = syscall.Rlimit{Cur: soft, Max: hard}
	}
	keys := [...]string{"pcapture1", "psource1", "pshell1", "parm1_head", "parm1_query", "parm1_base",
		"policy1_000", "policy1_001", "policy1_010", "policy1_011", "policy1_100", "policy1_101", "policy1_110", "policy1_111"}
	for i, row := range source.Variants {
		if !bytes.Equal(row[0], []byte(`"`+keys[i]+`"`)) {
			return original, errRetainIdentity
		}
		if i == 5 && bytes.Equal(row[1], []byte("null")) {
			continue
		}
		var fields [13]json.RawMessage
		if decodeRetainCanonical(row[1], &fields) != nil {
			return original, errRetainIdentity
		}
		variant := &original.variants[i]
		for j, target := range []*[4]uint32{&variant.uids, &variant.gids} {
			var values [4]string
			if retainStringTuple(fields[j], values[:]) != nil {
				return original, errRetainIdentity
			}
			for k, value := range values {
				n, err := retainUnsigned(value)
				if err != nil || n > 4294967294 {
					return original, errRetainIdentity
				}
				target[k] = uint32(n)
			}
		}
		variant.groups, err = retainNativeIndices(fields[2], 65536, 4294967294, false)
		if err != nil {
			return original, err
		}
		var caps [5]string
		if retainStringTuple(fields[3], caps[:]) != nil {
			return original, errRetainIdentity
		}
		for j, value := range caps {
			if !validLowerHex(value, 16) {
				return original, errRetainIdentity
			}
			n, err := strconv.ParseUint(value, 16, 64)
			if err != nil || n>>41 != 0 {
				return original, errRetainIdentity
			}
			variant.caps[j] = n
		}
		for j, target := range []*uint64{&variant.nnp, &variant.seccomp, &variant.filters, &variant.personality} {
			var value string
			if json.Unmarshal(fields[j+4], &value) != nil || !bytes.Equal(fields[j+4], encodeJSON(value)) {
				return original, errRetainIdentity
			}
			n, err := retainUnsigned(value)
			if err != nil || j == 0 && n > 1 || j == 1 && n > 2 || j == 3 && n > 4294967295 {
				return original, errRetainIdentity
			}
			*target = n
		}
		var mask string
		if json.Unmarshal(fields[8], &mask) != nil || !bytes.Equal(fields[8], encodeJSON(mask)) ||
			len(mask) != 4 || mask[0] != '0' {
			return original, errRetainIdentity
		}
		for _, digit := range mask {
			if digit < '0' || digit > '7' {
				return original, errRetainIdentity
			}
		}
		value, err := strconv.ParseUint(mask, 8, 32)
		if err != nil {
			return original, err
		}
		variant.umask = uint32(value)
		variant.affinity, err = retainNativeIndices(fields[9], 8192, 8191, true)
		if err != nil || !bytes.Equal(fields[10], []byte(`"init"`)) ||
			!bytes.Equal(fields[11], []byte(`"init"`)) || !bytes.Equal(fields[12], []byte(`"/src"`)) {
			return original, errRetainIdentity
		}
		variant.present = true
	}
	return original, nil
}

func retainNativeIndices(raw json.RawMessage, cap int, maximum uint64, nonempty bool) ([]uint32, error) {
	if len(raw) < 2 || raw[0] != '[' || raw[len(raw)-1] != ']' {
		return nil, errRetainIdentity
	}
	count := 0
	var previous uint64
	for offset := 1; offset < len(raw)-1; {
		if raw[offset] != '"' {
			return nil, errRetainIdentity
		}
		start := offset + 1
		offset = start
		for offset < len(raw)-1 && raw[offset] >= '0' && raw[offset] <= '9' {
			offset++
		}
		if offset >= len(raw)-1 || raw[offset] != '"' {
			return nil, errRetainIdentity
		}
		n, err := retainUnsigned(string(raw[start:offset]))
		if err != nil || n > maximum || count > 0 && n <= previous || count >= cap {
			return nil, errRetainIdentity
		}
		previous, count = n, count+1
		offset++
		if offset != len(raw)-1 {
			if raw[offset] != ',' || offset+1 == len(raw)-1 {
				return nil, errRetainIdentity
			}
			offset++
		}
	}
	if nonempty && count == 0 {
		return nil, errRetainIdentity
	}
	values := make([]uint32, count)
	offset := 2
	for i := range values {
		end := offset
		for raw[end] != '"' {
			end++
		}
		n, _ := retainUnsigned(string(raw[offset:end]))
		values[i] = uint32(n)
		offset = end + 3
	}
	return values, nil
}

func retainNativeValues(fields [4]string) (retainNativeState, error) {
	var state retainNativeState
	soft, err := retainUnsigned(fields[0])
	if err != nil {
		return state, err
	}
	hard, err := retainUnsigned(fields[1])
	if err != nil {
		return state, err
	}
	if soft > hard {
		return state, errRetainIdentity
	}
	var masks [2]uint64
	for i, literal := range fields[2:] {
		if !validLowerHex(literal, 16) {
			return state, errRetainIdentity
		}
		value, err := strconv.ParseUint(literal, 16, 64)
		if err != nil {
			return state, err
		}
		if value&((uint64(1)<<(syscall.SIGKILL-1))|(uint64(1)<<(syscall.SIGSTOP-1))) != 0 {
			return state, errRetainIdentity
		}
		masks[i] = value
	}
	state.nofile = syscall.Rlimit{Cur: soft, Max: hard}
	state.mask, state.ignore = masks[0], masks[1]
	return state, nil
}

var retainStartupKeys = [5]string{"GODEBUG", "GOMAXPROCS", "GOGC", "GOMEMLIMIT", "GOTRACEBACK"}

type retainNativeInsertion struct {
	index int
	key   string
	value string
}

type retainNativeMetadata struct {
	run         string
	environment []string
	argv        []string
	directory   uint64
	fifo        syscall.Stat_t
	state       retainNativeState
}

func retainStartupKey(key string) int {
	for i, candidate := range retainStartupKeys {
		if key == candidate {
			return i
		}
	}
	return -1
}

func retainNativeCommand(run string, environment []string, rendezvous [6]string, state [4]string, argv []string) ([]string, error) {
	if !validLowerHex(run, 16) || len(argv) == 0 || argv[0] == "" || argv[0] == "." || argv[0] == ".." {
		return nil, errRetainIdentity
	}
	for _, argument := range argv {
		if strings.IndexByte(argument, 0) >= 0 {
			return nil, errRetainIdentity
		}
	}
	if _, err := retainNativeValues(state); err != nil {
		return nil, err
	}
	for _, value := range rendezvous {
		if _, err := retainUnsigned(value); err != nil {
			return nil, err
		}
	}
	var insertions [5]retainNativeInsertion
	count := 0
	for i, entry := range environment {
		key, value, found := strings.Cut(entry, "=")
		if !found || key == "" || strings.IndexByte(entry, 0) >= 0 {
			return nil, errRetainIdentity
		}
		for _, earlier := range environment[:i] {
			earlierKey, _, _ := strings.Cut(earlier, "=")
			if earlierKey == key {
				return nil, errRetainIdentity
			}
		}
		if retainStartupKey(key) >= 0 {
			if count == len(insertions) {
				return nil, errRetainIdentity
			}
			insertions[count] = retainNativeInsertion{i, key, value}
			count++
		}
	}
	command := make([]string, 0, 18+3*count+len(argv))
	command = append(command, "-bench-retain", "native-bootstrap", "nb1", run, strconv.Itoa(len(environment)), strconv.Itoa(count))
	for _, insertion := range insertions[:count] {
		command = append(command, strconv.Itoa(insertion.index), insertion.key, insertion.value)
	}
	command = append(command, rendezvous[:]...)
	command = append(command, state[:]...)
	command = append(command, strconv.Itoa(len(argv)), "--")
	command = append(command, argv...)
	return command, nil
}

func decodeRetainNativeMetadata(args, safe []string) (retainNativeMetadata, error) {
	var metadata retainNativeMetadata
	if len(args) < 17 || args[0] != "nb1" || !validLowerHex(args[1], 16) {
		return metadata, errRetainIdentity
	}
	metadata.run = args[1]
	n, err := retainUnsigned(args[2])
	if err != nil {
		return metadata, err
	}
	m, err := retainUnsigned(args[3])
	if err != nil || m > 5 || n != uint64(len(safe))+m {
		return metadata, errRetainIdentity
	}
	start := 4 + 3*int(m)
	if len(args)-start < 13 {
		return metadata, errRetainIdentity
	}
	var insertions [5]retainNativeInsertion
	seen := uint8(0)
	previous := -1
	for i := range int(m) {
		fields := args[4+3*i : 7+3*i]
		position, err := retainUnsigned(fields[0])
		key := retainStartupKey(fields[1])
		if err != nil || position >= n || key < 0 || seen&(1<<key) != 0 ||
			position > uint64(^uint(0)>>1) || int(position) <= previous || strings.IndexByte(fields[2], 0) >= 0 {
			return metadata, errRetainIdentity
		}
		seen |= 1 << key
		previous = int(position)
		insertions[i] = retainNativeInsertion{previous, fields[1], fields[2]}
	}
	var object [6]uint64
	for i, literal := range args[start : start+6] {
		object[i], err = retainUnsigned(literal)
		if err != nil {
			return metadata, err
		}
	}
	if object[0] > 0xffffffff || object[1] > 0xffffffff || object[4] > 0xffffffff || object[5] > 0xffffffff {
		return metadata, errRetainIdentity
	}
	metadata.directory = object[2]
	metadata.fifo.Dev = uint64((object[0]&0xfff)<<8 | (object[0]&^uint64(0xfff))<<32 |
		(object[1] & 0xff) | (object[1]&^uint64(0xff))<<12)
	metadata.fifo.Ino, metadata.fifo.Uid, metadata.fifo.Gid = object[3], uint32(object[4]), uint32(object[5])
	var original [4]string
	copy(original[:], args[start+6:start+10])
	metadata.state, err = retainNativeValues(original)
	if err != nil {
		return metadata, err
	}
	argc, err := retainUnsigned(args[start+10])
	if err != nil || args[start+11] != "--" || argc == 0 || argc != uint64(len(args)-start-12) {
		return metadata, errRetainIdentity
	}
	metadata.argv = args[start+12:]
	if metadata.argv[0] == "" || metadata.argv[0] == "." || metadata.argv[0] == ".." {
		return metadata, errRetainIdentity
	}
	for _, argument := range metadata.argv {
		if strings.IndexByte(argument, 0) >= 0 {
			return metadata, errRetainIdentity
		}
	}
	for i, entry := range safe {
		key, _, found := strings.Cut(entry, "=")
		if !found || key == "" || retainStartupKey(key) >= 0 || strings.IndexByte(entry, 0) >= 0 {
			return metadata, errRetainIdentity
		}
		for _, earlier := range safe[:i] {
			earlierKey, _, _ := strings.Cut(earlier, "=")
			if earlierKey == key {
				return metadata, errRetainIdentity
			}
		}
	}
	metadata.environment = make([]string, int(n))
	safeIndex, insertionIndex := 0, 0
	for i := range metadata.environment {
		if insertionIndex < int(m) && insertions[insertionIndex].index == i {
			insertion := insertions[insertionIndex]
			metadata.environment[i] = insertion.key + "=" + insertion.value
			insertionIndex++
		} else {
			if safeIndex >= len(safe) {
				return retainNativeMetadata{}, errRetainIdentity
			}
			metadata.environment[i] = safe[safeIndex]
			safeIndex++
		}
	}
	return metadata, nil
}

type retainNativeError struct {
	token    string
	errno    syscall.Errno
	cleanup  string
	closeErr syscall.Errno
}

func retainNativeErrno(err error) syscall.Errno {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno
	}
	return 0
}

func retainNativePrequalification(token string) bool {
	switch token {
	case "meta", "wopen", "wstat", "wtype", "wbind", "wfl", "wfd", "wflags", "wcap", "wbound":
		return true
	}
	return false
}

func retainNativeFailureValid(prefix string, failure retainNativeError) bool {
	row, ok := retainNativeMap(failure.token)
	if !ok || failure.errno > 4095 || failure.closeErr > 4095 ||
		prefix != "fail1" && prefix != "execerr1" ||
		(prefix == "fail1") != retainNativePrequalification(failure.token) {
		return false
	}
	if failure.errno == 0 && !row.zero {
		return false
	}
	if failure.errno != 0 && (strings.Contains(row.id, ":validate:") ||
		strings.Contains(row.id, ":decode:") || strings.Contains(row.id, ":hash:")) {
		return false
	}
	if failure.cleanup == "" || failure.cleanup == "none" {
		return failure.closeErr == 0
	}
	closeRow, ok := retainNativeMap(failure.cleanup)
	return ok && closeRow.cleanup && !row.cleanup && failure.closeErr != 0 &&
		!retainNativePrequalification(failure.token)
}

func decodeRetainNativeFailure(data []byte, prefix, run string) (retainNativeError, error) {
	var failure retainNativeError
	if len(data) == 0 || len(data) > 64 || data[len(data)-1] != '\n' || !validLowerHex(run, 16) {
		return failure, errRetainIdentity
	}
	var fields [6][]byte
	remaining := data[:len(data)-1]
	for i := range fields {
		if i == len(fields)-1 {
			if bytes.IndexByte(remaining, ':') >= 0 {
				return failure, errRetainIdentity
			}
			fields[i] = remaining
		} else {
			index := bytes.IndexByte(remaining, ':')
			if index < 0 {
				return failure, errRetainIdentity
			}
			fields[i], remaining = remaining[:index], remaining[index+1:]
		}
	}
	if !bytes.Equal(fields[0], []byte(prefix)) || !bytes.Equal(fields[1], []byte(run)) {
		return failure, errRetainIdentity
	}
	primary, err := retainUnsigned(string(fields[3]))
	if err != nil || primary > 4095 {
		return failure, errRetainIdentity
	}
	cleanup, err := retainUnsigned(string(fields[5]))
	if err != nil || cleanup > 4095 {
		return failure, errRetainIdentity
	}
	failure = retainNativeError{token: string(fields[2]), errno: syscall.Errno(primary),
		cleanup: string(fields[4]), closeErr: syscall.Errno(cleanup)}
	if !retainNativeFailureValid(prefix, failure) {
		return retainNativeError{}, errRetainIdentity
	}
	return failure, nil
}

func retainNativeReport(fd int, prefix, run string, failure retainNativeError, ops retainOps) int {
	if !validLowerHex(run, 16) {
		return 125
	}
	cleanup := failure.cleanup
	if cleanup == "" {
		cleanup = "none"
	}
	var buffer [64]byte
	if len(prefix)+len(run)+len(failure.token)+len(cleanup)+14 > len(buffer) ||
		!retainNativeFailureValid(prefix, failure) || (fd < 0) != (prefix == "fail1") {
		return 126
	}
	record := append(buffer[:0], prefix...)
	record = append(record, ':')
	record = append(record, run...)
	record = append(record, ':')
	record = append(record, failure.token...)
	record = append(record, ':')
	record = strconv.AppendUint(record, uint64(failure.errno), 10)
	record = append(record, ':')
	record = append(record, cleanup...)
	record = append(record, ':')
	record = strconv.AppendUint(record, uint64(failure.closeErr), 10)
	record = append(record, '\n')
	if fd < 0 {
		fd = 1
	}
	n, err := ops.nativeWrite(fd, record)
	if err != nil || n != len(record) {
		return 126
	}
	return 125
}

func retainNativeAffinity(pid int, buffer []byte) (int, error) {
	if len(buffer) == 0 {
		return 0, syscall.EINVAL
	}
	n, _, errno := syscall.RawSyscall(syscall.SYS_SCHED_GETAFFINITY, uintptr(pid),
		uintptr(len(buffer)), uintptr(unsafe.Pointer(&buffer[0])))
	runtime.KeepAlive(buffer)
	if errno != 0 {
		return 0, errno
	}
	return int(n), nil
}

func retainNativePersonality(value uintptr) (uintptr, error) {
	n, _, errno := syscall.RawSyscall(syscall.SYS_PERSONALITY, value, 0, 0)
	if errno != 0 {
		return 0, errno
	}
	return n, nil
}

func retainNativeClose(file *os.File, token string, failure retainNativeError, ops retainOps) retainNativeError {
	closeFile := ops.close
	if closeFile == nil {
		closeFile = (*os.File).Close
	}
	if err := closeFile(file); err != nil {
		if failure.token == "" {
			failure.token, failure.errno = token, retainNativeErrno(err)
		} else {
			failure.cleanup, failure.closeErr = token, retainNativeErrno(err)
		}
	}
	return failure
}

func retainNativeSourceRead(path, base string, buffer []byte, ops retainOps) (int, retainNativeError) {
	open := ops.open
	if open == nil {
		open = os.OpenFile
	}
	file, err := open(path, syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return 0, retainNativeError{token: base + "o", errno: retainNativeErrno(err)}
	}
	read := ops.read
	if read == nil {
		read = (*os.File).Read
	}
	size := 0
	var failure retainNativeError
	for {
		n, err := read(file, buffer[size:])
		if n < 0 || n > len(buffer)-size {
			failure.token = base + "d"
			break
		}
		size += n
		if size == len(buffer) {
			failure.token = base + "d"
			break
		}
		if err == io.EOF {
			break
		}
		if err != nil || n == 0 {
			failure = retainNativeError{token: base + "r", errno: retainNativeErrno(err)}
			break
		}
	}
	return size, retainNativeClose(file, base+"c", failure, ops)
}

type retainNativeStatValues struct {
	pid, group, session, start uint64
}

func retainNativeStat(data []byte) (retainNativeStatValues, bool) {
	var values retainNativeStatValues
	open, close := bytes.IndexByte(data, '('), bytes.LastIndexByte(data, ')')
	if len(data) == 0 || data[len(data)-1] != '\n' || open < 2 || close <= open ||
		close+2 >= len(data)-1 || data[open-1] != ' ' || data[close+1] != ' ' {
		return values, false
	}
	pid, err := retainUnsigned(string(data[:open-1]))
	if err != nil || pid == 0 || pid > 2147483647 {
		return values, false
	}
	values.pid = pid
	remaining := data[close+2 : len(data)-1]
	for field := 3; field <= 52; field++ {
		end := bytes.IndexByte(remaining, ' ')
		if field == 52 {
			if end >= 0 {
				return retainNativeStatValues{}, false
			}
			end = len(remaining)
		} else if end < 1 {
			return retainNativeStatValues{}, false
		}
		value := remaining[:end]
		if field != 52 {
			remaining = remaining[end+1:]
		}
		if field == 3 {
			if len(value) != 1 || strings.IndexByte("RSDTtXZPI", value[0]) < 0 {
				return retainNativeStatValues{}, false
			}
			continue
		}
		signed := false
		switch field {
		case 4, 5, 6, 7, 8, 16, 17, 18, 19, 20, 38, 39, 44, 52:
			signed = true
		}
		negative := len(value) > 0 && value[0] == '-'
		if negative {
			if !signed {
				return retainNativeStatValues{}, false
			}
			value = value[1:]
		}
		n, err := retainUnsigned(string(value))
		if err != nil || signed && (negative && (n == 0 || n > 1<<63) || !negative && n > 1<<63-1) {
			return retainNativeStatValues{}, false
		}
		switch field {
		case 5, 6:
			if negative || n > 2147483647 {
				return retainNativeStatValues{}, false
			}
			if field == 5 {
				values.group = n
			} else {
				values.session = n
			}
		case 22:
			values.start = n
		}
	}
	return values, values.start != 0
}

func retainNativeStatusIDs(data []byte) (uint64, uint64, bool) {
	var identity [2]uint64
	seen := uint8(0)
	for len(data) > 0 {
		end := bytes.IndexByte(data, '\n')
		if end < 0 {
			return 0, 0, false
		}
		line := data[:end]
		data = data[end+1:]
		for i, name := range [...]string{"Pid:\t", "Tgid:\t"} {
			if bytes.HasPrefix(line, []byte(name)) {
				bit := uint8(1 << i)
				n, err := retainUnsigned(string(line[len(name):]))
				if err != nil || n == 0 || n > 2147483647 || seen&bit != 0 {
					return 0, 0, false
				}
				identity[i], seen = n, seen|bit
			}
		}
	}
	return identity[0], identity[1], seen == 3
}

var retainSelfNames = [...]string{"cwd", "src", "exe", "mnt", "pid", "pid_for_children", "user", "net", "uts", "ipc", "cgroup", "time", "time_for_children"}
var retainSelfBases = [...]string{"cw", "sx", "ex", "nm", "np", "nq", "nu", "nn", "nt", "ni", "nc", "nx", "ny"}

func retainNativeObject(role int, scratch []byte, ops retainOps) (syscall.Stat_t, [32]byte, bool, retainNativeError) {
	var st syscall.Stat_t
	var digest [32]byte
	base := retainSelfBases[role]
	path, flags := ".", syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_DIRECTORY|syscall.O_NOFOLLOW
	switch role {
	case 1:
		path = "/src"
	case 2:
		path, flags = "/proc/thread-self/exe", syscall.O_RDONLY|syscall.O_CLOEXEC
	}
	var namespace uint64
	if role >= 3 {
		path, flags = "/proc/thread-self/ns/"+retainSelfNames[role], syscall.O_RDONLY|syscall.O_CLOEXEC
		link := ops.readlink
		if link == nil {
			link = syscall.Readlink
		}
		n, err := link(path, scratch[:64])
		if errors.Is(err, syscall.ENOENT) {
			return st, digest, true, retainNativeError{}
		}
		if err != nil {
			return st, digest, false, retainNativeError{token: base + "l", errno: retainNativeErrno(err)}
		}
		name := retainSelfNames[role]
		switch name {
		case "pid_for_children":
			name = "pid"
		case "time_for_children":
			name = "time"
		}
		prefix := name + ":["
		if n <= len(prefix)+1 || n >= 64 || !bytes.HasPrefix(scratch[:n], []byte(prefix)) || scratch[n-1] != ']' {
			return st, digest, false, retainNativeError{token: base + "d"}
		}
		namespace, err = retainUnsigned(string(scratch[len(prefix) : n-1]))
		if err != nil || namespace == 0 {
			return st, digest, false, retainNativeError{token: base + "d"}
		}
	}
	open := ops.open
	if open == nil {
		open = os.OpenFile
	}
	file, err := open(path, flags, 0)
	if err != nil {
		return st, digest, false, retainNativeError{token: base + "o", errno: retainNativeErrno(err)}
	}
	fd, err := retainFileFD(file)
	var failure retainNativeError
	stat := ops.fstat
	if stat == nil {
		stat = syscall.Fstat
	}
	if err == nil {
		err = stat(fd, &st)
	}
	if err != nil {
		failure = retainNativeError{token: base + "f", errno: retainNativeErrno(err)}
	} else if st.Mtim.Sec < 0 || st.Ctim.Sec < 0 || st.Mtim.Nsec < 0 || st.Mtim.Nsec >= 1000000000 ||
		st.Ctim.Nsec < 0 || st.Ctim.Nsec >= 1000000000 || st.Size < 0 ||
		role < 2 && st.Mode&syscall.S_IFMT != syscall.S_IFDIR ||
		role == 2 && (st.Mode&syscall.S_IFMT != syscall.S_IFREG || st.Nlink != 1 || st.Size == 0 || st.Size > 33554432 || st.Mode&0022 != 0) {
		failure.token = base + "d"
	} else if role >= 3 {
		statfs := ops.fstatfs
		if statfs == nil {
			statfs = syscall.Fstatfs
		}
		var fs syscall.Statfs_t
		if err := statfs(fd, &fs); err != nil {
			failure = retainNativeError{token: base + "v", errno: retainNativeErrno(err)}
		} else if fs.Type != 0x6e736673 {
			failure.token = base + "d"
		} else if st.Ino != namespace {
			failure.token = "nsb"
		}
	} else if role == 2 {
		pread := ops.pread
		if pread == nil {
			pread = syscall.Pread
		}
		hash := sha256.New()
		var offset int64
		for {
			n, err := pread(fd, scratch, offset)
			if n < 0 || n > len(scratch) {
				failure.token = "exh"
				break
			}
			if n > 0 {
				if offset > st.Size-int64(n) {
					failure.token = "exh"
					break
				}
				_, _ = hash.Write(scratch[:n])
				offset += int64(n)
			}
			if err != nil && err != io.EOF {
				failure = retainNativeError{token: "exr", errno: retainNativeErrno(err)}
				break
			}
			if n == 0 || err == io.EOF {
				if offset != st.Size {
					failure.token = "exh"
				}
				break
			}
		}
		if failure.token == "" {
			var after syscall.Stat_t
			if err := stat(fd, &after); err != nil {
				failure = retainNativeError{token: "exf", errno: retainNativeErrno(err)}
			} else if st.Dev != after.Dev || st.Ino != after.Ino || st.Mode != after.Mode ||
				st.Uid != after.Uid || st.Gid != after.Gid || st.Nlink != after.Nlink ||
				st.Size != after.Size || st.Mtim != after.Mtim || st.Ctim != after.Ctim {
				failure.token = "exb"
			} else {
				hash.Sum(digest[:0])
			}
		}
	}
	failure = retainNativeClose(file, base+"c", failure, ops)
	return st, digest, false, failure
}

func retainNativeSelf(run string, buffer *[1024]byte, ops retainOps) (int, retainNativeError) {
	if os.Getpid() != 1 {
		return 0, retainNativeError{token: "statebind"}
	}
	tid := syscall.Gettid()
	var source [65537]byte
	var starts [2]uint64
	for i, path := range [...]string{"/proc/1/stat", "/proc/thread-self/stat"} {
		n, failure := retainNativeSourceRead(path, "t", source[:], ops)
		if failure.token != "" {
			return 0, failure
		}
		pid := 1
		if i == 1 {
			pid = tid
		}
		stat, ok := retainNativeStat(source[:n])
		if !ok {
			return 0, retainNativeError{token: "td"}
		}
		if stat.pid != uint64(pid) || stat.group != 1 || stat.session != 1 {
			return 0, retainNativeError{token: "statebind"}
		}
		starts[i] = stat.start
	}
	for i, path := range [...]string{"/proc/1/status", "/proc/thread-self/status"} {
		n, failure := retainNativeSourceRead(path, "s", source[:], ops)
		if failure.token != "" {
			return 0, failure
		}
		pid := 1
		if i == 1 {
			pid = tid
		}
		actualPID, actualTGID, ok := retainNativeStatusIDs(source[:n])
		if !ok {
			return 0, retainNativeError{token: "sd"}
		}
		if actualPID != uint64(pid) || actualTGID != 1 {
			return 0, retainNativeError{token: "statebind"}
		}
	}
	personality, err := ops.personality(0xffffffff)
	if err != nil {
		return 0, retainNativeError{token: "persget", errno: retainNativeErrno(err)}
	}
	exe, digest, _, failure := retainNativeObject(2, buffer[:], ops)
	if failure.token != "" {
		return 0, failure
	}
	copy(buffer[:], "self1:"+run+":0000\n")
	out := buffer[:28]
	for _, n := range [...]uint64{1, 1, uint64(tid), starts[0], starts[1], uint64(personality)} {
		out = binary.LittleEndian.AppendUint64(out, n)
	}
	length := len(out)
	n, err := ops.getcwd(buffer[length+2 : length+131])
	if err != nil {
		return 0, retainNativeError{token: "cwdget", errno: retainNativeErrno(err)}
	}
	if n < 2 || n > 129 || buffer[length+1+n] != 0 ||
		bytes.IndexByte(buffer[length+2:length+1+n], 0) >= 0 {
		return 0, retainNativeError{token: "cwd"}
	}
	if !bytes.Equal(buffer[length+2:length+1+n], []byte("/src")) {
		return 0, retainNativeError{token: "statebind"}
	}
	binary.LittleEndian.PutUint16(buffer[length:length+2], uint16(n-1))
	out = buffer[:length+1+n]
	length = len(out)
	link := ops.readlink
	if link == nil {
		link = syscall.Readlink
	}
	n, err = link("/proc/thread-self/exe", buffer[length+2:length+131])
	if err != nil {
		return 0, retainNativeError{token: "exl", errno: retainNativeErrno(err)}
	}
	if n < 1 || n > 128 || bytes.IndexByte(buffer[length+2:length+2+n], 0) >= 0 {
		return 0, retainNativeError{token: "exd"}
	}
	if !bytes.Equal(buffer[length+2:length+2+n], []byte("/usr/local/libexec/boxset/redact")) {
		return 0, retainNativeError{token: "statebind"}
	}
	binary.LittleEndian.PutUint16(buffer[length:length+2], uint16(n))
	out = buffer[:length+2+n]
	for role := range 3 {
		st := exe
		if role != 2 {
			var failure retainNativeError
			st, _, _, failure = retainNativeObject(role, buffer[len(out):], ops)
			if failure.token != "" {
				return 0, failure
			}
		}
		major, minor := retainDevice(st.Dev)
		for _, value := range [...]uint64{major, minor, st.Ino, uint64(st.Mode), uint64(st.Uid), uint64(st.Gid),
			st.Nlink, uint64(st.Size), uint64(st.Mtim.Sec), uint64(st.Mtim.Nsec), uint64(st.Ctim.Sec), uint64(st.Ctim.Nsec)} {
			out = binary.LittleEndian.AppendUint64(out, value)
		}
	}
	out = append(out, digest[:]...)
	for role := 3; role < len(retainSelfNames); role++ {
		st, _, absent, failure := retainNativeObject(role, buffer[len(out):], ops)
		if failure.token != "" {
			return 0, failure
		}
		errno := uint64(0)
		if absent {
			errno = 2
		}
		major, minor := retainDevice(st.Dev)
		for _, value := range [...]uint64{errno, major, minor, st.Ino} {
			out = binary.LittleEndian.AppendUint64(out, value)
		}
	}
	size := len(out) - 28
	const digits = "0123456789abcdef"
	for i := range 4 {
		buffer[23+i] = digits[(size>>uint((3-i)*4))&15]
	}
	out = append(out, '\n')
	return len(out), retainNativeError{}
}

func retainNativeSignalMask(value *uint64, write bool) error {
	var input, output *uint64
	if write {
		input = value
	} else {
		output = value
	}
	_, _, errno := syscall.RawSyscall6(syscall.SYS_RT_SIGPROCMASK, 2,
		uintptr(unsafe.Pointer(input)), uintptr(unsafe.Pointer(output)), 8, 0, 0)
	runtime.KeepAlive(value)
	if errno != 0 {
		return errno
	}
	return nil
}

type retainNativeAction struct {
	handler, flags, restorer, mask uint64
}

func retainNativeSignalAction(signal int, input, output *retainNativeAction) error {
	_, _, errno := syscall.RawSyscall6(syscall.SYS_RT_SIGACTION, uintptr(signal),
		uintptr(unsafe.Pointer(input)), uintptr(unsafe.Pointer(output)), 8, 0, 0)
	runtime.KeepAlive(input)
	runtime.KeepAlive(output)
	if errno != 0 {
		return errno
	}
	return nil
}

func retainNativeRestore(state retainNativeState, ops retainOps) retainNativeError {
	if err := ops.setrlimit(syscall.RLIMIT_NOFILE, &state.nofile); err != nil {
		return retainNativeError{token: "nofileset", errno: retainNativeErrno(err)}
	}
	var actual syscall.Rlimit
	if err := ops.getrlimit(syscall.RLIMIT_NOFILE, &actual); err != nil {
		return retainNativeError{token: "nofileget", errno: retainNativeErrno(err)}
	}
	if actual != state.nofile {
		return retainNativeError{token: "nofilebind"}
	}
	for signal := 1; signal <= 64; signal++ {
		if signal == int(syscall.SIGKILL) || signal == int(syscall.SIGSTOP) {
			continue
		}
		var action retainNativeAction
		if err := ops.signalAction(signal, nil, &action); err != nil {
			return retainNativeError{token: "ignget", errno: retainNativeErrno(err)}
		}
		ignored := state.ignore&(uint64(1)<<(signal-1)) != 0
		if (action.handler == 1) != ignored {
			replacement := retainNativeAction{}
			if ignored {
				replacement.handler = 1
			}
			if err := ops.signalAction(signal, &replacement, nil); err != nil {
				return retainNativeError{token: "ignset", errno: retainNativeErrno(err)}
			}
		}
		if err := ops.signalAction(signal, nil, &action); err != nil {
			return retainNativeError{token: "ignget", errno: retainNativeErrno(err)}
		}
		if (action.handler == 1) != ignored {
			return retainNativeError{token: "statebind"}
		}
	}
	var mask uint64
	if err := ops.signalMask(&mask, false); err != nil {
		return retainNativeError{token: "maskget", errno: retainNativeErrno(err)}
	}
	if mask != state.mask {
		if err := ops.signalMask(&state.mask, true); err != nil {
			return retainNativeError{token: "maskset", errno: retainNativeErrno(err)}
		}
	}
	if err := ops.signalMask(&mask, false); err != nil {
		return retainNativeError{token: "maskget", errno: retainNativeErrno(err)}
	}
	if mask != state.mask {
		return retainNativeError{token: "statebind"}
	}
	return retainNativeError{}
}

func retainNativeWriter(fd int, expected syscall.Stat_t, ops retainOps) retainNativeError {
	stat := ops.fstat
	if stat == nil {
		stat = syscall.Fstat
	}
	var actual syscall.Stat_t
	if err := stat(fd, &actual); err != nil {
		return retainNativeError{token: "wstat", errno: retainNativeErrno(err)}
	}
	if actual.Mode&syscall.S_IFMT != syscall.S_IFIFO {
		return retainNativeError{token: "wtype"}
	}
	if actual.Dev != expected.Dev || actual.Ino != expected.Ino ||
		actual.Uid != expected.Uid || actual.Gid != expected.Gid || actual.Mode&07777 != 0600 {
		return retainNativeError{token: "wbind"}
	}
	status, err := retainFcntl(uintptr(fd), syscall.F_GETFL, 0, ops)
	if err != nil {
		return retainNativeError{token: "wfl", errno: retainNativeErrno(err)}
	}
	flags, err := retainFcntl(uintptr(fd), syscall.F_GETFD, 0, ops)
	if err != nil {
		return retainNativeError{token: "wfd", errno: retainNativeErrno(err)}
	}
	if status&syscall.O_ACCMODE != syscall.O_WRONLY || status&syscall.O_NONBLOCK == 0 || flags != syscall.FD_CLOEXEC {
		return retainNativeError{token: "wflags"}
	}
	capacity, err := retainFcntl(uintptr(fd), 1032, 0, ops)
	if err != nil {
		return retainNativeError{token: "wcap", errno: retainNativeErrno(err)}
	}
	if capacity != 4096 {
		return retainNativeError{token: "wbound"}
	}
	return retainNativeError{}
}

func retainNativeBootstrap(args, environment []string, stdin io.Reader, ops retainOps) int {
	metadata, err := decodeRetainNativeMetadata(args, environment)
	run := ""
	if len(args) > 1 {
		run = args[1]
	}
	if err != nil {
		return retainNativeReport(-1, "fail1", run, retainNativeError{token: "meta"}, ops)
	}
	runtime.LockOSThread()
	open := ops.open
	if open == nil {
		open = os.OpenFile
	}
	writer, err := open("/usr/local/libexec/boxset/exec-error/error",
		syscall.O_WRONLY|syscall.O_NONBLOCK|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return retainNativeReport(-1, "fail1", run, retainNativeError{token: "wopen", errno: retainNativeErrno(err)}, ops)
	}
	defer runtime.KeepAlive(writer)
	fd, err := retainFileFD(writer)
	if err != nil {
		return retainNativeReport(-1, "fail1", run, retainNativeError{token: "wstat", errno: retainNativeErrno(err)}, ops)
	}
	if failure := retainNativeWriter(fd, metadata.fifo, ops); failure.token != "" {
		return retainNativeReport(-1, "fail1", run, failure, ops)
	}
	return retainNativeExecution(metadata, fd, stdin, ops)
}

func retainNativeExecution(metadata retainNativeMetadata, fd int, stdin io.Reader, ops retainOps) int {
	run := metadata.run
	fail := func(token string, err error) int {
		return retainNativeReport(fd, "execerr1", run, retainNativeError{token: token, errno: retainNativeErrno(err)}, ops)
	}
	var scratch [1024]byte
	n, failure := retainNativeSelf(run, &scratch, ops)
	if failure.token != "" {
		return retainNativeReport(fd, "execerr1", run, failure, ops)
	}
	written, err := ops.nativeWrite(1, scratch[:n])
	if err != nil || written != n {
		return fail("swrite", err)
	}
	ready := append(scratch[:0], "ready1:"...)
	ready = append(ready, run...)
	ready = append(ready, '\n')
	if n, err := ops.nativeWrite(1, ready); err != nil || n != len(ready) {
		return fail("ready", err)
	}
	if stdin == nil {
		stdin = os.Stdin
	}
	var release [26]byte
	n, readErr := io.ReadFull(stdin, release[:])
	if readErr != nil || n != len(release) {
		return fail("release", readErr)
	}
	var detection [1]byte
	n, readErr = stdin.Read(detection[:])
	if n != 0 || readErr != io.EOF || string(release[:]) != "release1:"+run+"\n" {
		if readErr != nil && readErr != io.EOF {
			return fail("release", readErr)
		}
		return fail("rshape", nil)
	}
	stat := ops.stat
	if stat == nil {
		stat = syscall.Lstat
	}
	var actual syscall.Stat_t
	if err := stat("/usr/local/libexec/boxset/exec-error/error", &actual); err == nil {
		return fail("nlinked", nil)
	} else if !errors.Is(err, syscall.ENOENT) {
		return fail("nlookup", err)
	}
	open := ops.open
	if open == nil {
		open = os.OpenFile
	}
	null, err := open("/dev/null", syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return fail("nullopen", err)
	}
	nullFD, err := retainFileFD(null)
	if err == nil {
		err = syscall.Dup3(nullFD, 0, 0)
	}
	if err != nil {
		failure := retainNativeClose(null, "nullclose", retainNativeError{token: "nulldup", errno: retainNativeErrno(err)}, ops)
		return retainNativeReport(fd, "execerr1", run, failure, ops)
	}
	flags, err := retainFcntl(0, syscall.F_GETFL, 0, ops)
	failure = retainNativeError{}
	if err != nil {
		failure = retainNativeError{token: "nullflags", errno: retainNativeErrno(err)}
	} else if flags&syscall.O_ACCMODE != syscall.O_RDONLY {
		failure.token = "nullbind"
	}
	failure = retainNativeClose(null, "nullclose", failure, ops)
	if failure.token != "" {
		return retainNativeReport(fd, "execerr1", run, failure, ops)
	}
	if failure := retainNativeRestore(metadata.state, ops); failure.token != "" {
		return retainNativeReport(fd, "execerr1", run, failure, ops)
	}
	if failure := retainNativeWorkState(&scratch, ops); failure.token != "" {
		return retainNativeReport(fd, "execerr1", run, failure, ops)
	}
	resolved, err := exec.LookPath(metadata.argv[0])
	if err != nil {
		return fail("lookup", err)
	}
	intent := append(scratch[:0], "exec1:"...)
	intent = append(intent, run...)
	intent = append(intent, '\n')
	if n, err := ops.nativeWrite(1, intent); err != nil || n != len(intent) {
		return fail("intent", err)
	}
	for {
		err := syscall.Exec(resolved, metadata.argv, metadata.environment)
		if !errors.Is(err, syscall.EINTR) {
			return fail("exec", err)
		}
	}
}

func retainNativeWorkState(scratch *[1024]byte, ops retainOps) retainNativeError {
	n, err := ops.getcwd(scratch[:129])
	if err != nil {
		return retainNativeError{token: "cwdget", errno: retainNativeErrno(err)}
	}
	if n != 5 || !bytes.Equal(scratch[:n], []byte("/src\x00")) {
		return retainNativeError{token: "statebind"}
	}
	if _, err := ops.personality(0xffffffff); err != nil {
		return retainNativeError{token: "persget", errno: retainNativeErrno(err)}
	}
	n, err = ops.getaffinity(0, scratch[:])
	if err != nil {
		return retainNativeError{token: "affget", errno: retainNativeErrno(err)}
	}
	if n <= 0 || n > len(scratch) {
		return retainNativeError{token: "statebind"}
	}
	for resource := range 16 {
		if resource == syscall.RLIMIT_NOFILE {
			continue
		}
		var limit syscall.Rlimit
		if err := ops.getrlimit(resource, &limit); err != nil {
			return retainNativeError{token: "limget", errno: retainNativeErrno(err)}
		}
		if limit.Cur > limit.Max {
			return retainNativeError{token: "statebind"}
		}
	}
	var source [65537]byte
	for _, item := range [...]struct{ path, base string }{
		{"/proc/thread-self/status", "s"}, {"/proc/thread-self/stat", "t"},
	} {
		n, failure := retainNativeSourceRead(item.path, item.base, source[:], ops)
		if failure.token != "" {
			return failure
		}
		if item.base == "s" {
			pid, tgid, ok := retainNativeStatusIDs(source[:n])
			if !ok {
				return retainNativeError{token: "sd"}
			}
			if pid != uint64(syscall.Gettid()) || tgid != 1 {
				return retainNativeError{token: "statebind"}
			}
		} else if stat, ok := retainNativeStat(source[:n]); !ok {
			return retainNativeError{token: "td"}
		} else if stat.pid != uint64(syscall.Gettid()) || stat.group != 1 || stat.session != 1 {
			return retainNativeError{token: "statebind"}
		}
	}
	open := ops.open
	if open == nil {
		open = os.OpenFile
	}
	directory, err := open("/proc/thread-self/fd", syscall.O_RDONLY|syscall.O_CLOEXEC|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return retainNativeError{token: "fo", errno: retainNativeErrno(err)}
	}
	fd, err := retainFileFD(directory)
	if err != nil {
		return retainNativeClose(directory, "fc", retainNativeError{token: "fr", errno: retainNativeErrno(err)}, ops)
	}
	read := ops.dirent
	if read == nil {
		read = syscall.ReadDirent
	}
	var failure retainNativeError
	for failure.token == "" {
		n, err := read(fd, scratch[:])
		if err != nil {
			failure = retainNativeError{token: "fr", errno: retainNativeErrno(err)}
			break
		}
		if n < 0 || n > len(scratch) {
			failure.token = "fd"
			break
		}
		if n == 0 {
			break
		}
		for offset := 0; offset < n; {
			if n-offset < 20 {
				failure.token = "fd"
				break
			}
			size := int(binary.LittleEndian.Uint16(scratch[offset+16 : offset+18]))
			if size < 20 || size > n-offset {
				failure.token = "fd"
				break
			}
			entry := scratch[offset+19 : offset+size]
			end := bytes.IndexByte(entry, 0)
			if end < 0 {
				failure.token = "fd"
				break
			}
			name := string(entry[:end])
			offset += size
			if name == "." || name == ".." {
				continue
			}
			number, err := retainUnsigned(name)
			if err != nil || number > uint64(^uint(0)>>1) {
				failure.token = "fd"
				break
			}
			flags, err := retainFcntl(uintptr(number), syscall.F_GETFD, 0, ops)
			if err != nil {
				failure = retainNativeError{token: "ff", errno: retainNativeErrno(err)}
				break
			}
			if number < 3 && flags != 0 || number >= 3 && flags != syscall.FD_CLOEXEC {
				failure.token = "statebind"
				break
			}
			if number < 3 {
				flags, err := retainFcntl(uintptr(number), syscall.F_GETFL, 0, ops)
				if err != nil {
					failure = retainNativeError{token: "ff", errno: retainNativeErrno(err)}
					break
				}
				expected := uintptr(syscall.O_WRONLY)
				if number == 0 {
					expected = syscall.O_RDONLY
				}
				if flags&syscall.O_ACCMODE != expected {
					failure.token = "statebind"
					break
				}
			}
		}
	}
	return retainNativeClose(directory, "fc", failure, ops)
}

type retainConsumers struct {
	Required  []string `json:"required"`
	Auxiliary []string `json:"auxiliary"`
}

type retainRecipe struct {
	Slots         []string `json:"slots"`
	Prepare       []string `json:"prepare"`
	Positions     string   `json:"positions"`
	Workers       string   `json:"workers"`
	WindowSeconds string   `json:"window_seconds"`
	TimedCalls    string   `json:"timed_calls"`
	Warmups       string   `json:"warmups"`
	Jobs          string   `json:"jobs"`
	Demands       string   `json:"demands"`
}

type retainManifest struct {
	Schema        int                 `json:"schema"`
	Profile       string              `json:"profile"`
	Epoch         string              `json:"epoch"`
	OwnerBinding  retainOwnerBinding  `json:"owner_binding"`
	HostBinding   retainHostBinding   `json:"host_binding"`
	SourceBinding retainSourceBinding `json:"source_binding"`
	Domains       []json.RawMessage   `json:"domains"`
	Routes        [][2]string         `json:"routes"`
	Actors        []string            `json:"actors"`
	Consumers     retainConsumers     `json:"consumers"`
	Recipe        retainRecipe        `json:"recipe"`
	native        retainOriginalNativeState
}

type retainDomain struct {
	role      string
	fd        int
	root      [7]string
	fs        [10]string
	partition [5]string
	hardware  [6]string
	occupancy [8]string
	lifetime  [2]string
}

func retainUnsigned(s string) (uint64, error) {
	if len(s) == 0 || len(s) > 20 || len(s) > 1 && s[0] == '0' {
		return 0, errors.New("unsigned")
	}
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return 0, errors.New("unsigned")
		}
	}
	return strconv.ParseUint(s, 10, 64)
}

func retainStringTuple(raw json.RawMessage, dst []string) error {
	var fields []string
	if err := json.Unmarshal(raw, &fields); err != nil || len(fields) != len(dst) {
		return errors.New("tuple")
	}
	copy(dst, fields)
	if !bytes.Equal(raw, encodeJSON(fields)) {
		return errors.New("tuple canonical")
	}
	return nil
}

var retainDomainRoles = [...]string{"P", "H", "Q", "R", "W1", "W2", "W3", "W4", "W5", "W6", "W7"}

func decodeRetainDomain(raw json.RawMessage, index int) (retainDomain, error) {
	var d retainDomain
	var fields []json.RawMessage
	if json.Unmarshal(raw, &fields) != nil || len(fields) != 8 ||
		json.Unmarshal(fields[0], &d.role) != nil || json.Unmarshal(fields[1], &d.fd) != nil {
		return d, errors.New("domain")
	}
	if index < 0 || index >= len(retainDomainRoles) || d.role != retainDomainRoles[index] || d.fd != index+6 {
		return d, errors.New("domain role")
	}
	for i, tuple := range [][]string{d.root[:], d.fs[:], d.partition[:], d.hardware[:], d.occupancy[:], d.lifetime[:]} {
		if err := retainStringTuple(fields[i+2], tuple); err != nil {
			return d, err
		}
	}
	for _, tuple := range [][]string{d.root[:6], d.fs[1:], d.partition[:], d.occupancy[:]} {
		for _, value := range tuple {
			if _, err := retainUnsigned(value); err != nil {
				return d, err
			}
		}
	}
	if d.root[6] != "0700" || d.hardware[4] != "pcie" || d.lifetime[1] != "maintained-no-reuse" ||
		!retainOwnerToken(d.lifetime[0]) {
		return d, errors.New("domain profile")
	}
	for _, value := range d.hardware {
		if len(value) == 0 || len(value) > 128 {
			return d, errors.New("hardware")
		}
		for i := range len(value) {
			if value[i] < 32 || value[i] > 126 {
				return d, errors.New("hardware character")
			}
		}
	}
	return d, nil
}

func retainHash(data []byte) string {
	sum := sha256.Sum256(data)
	return fmt.Sprintf("%x", sum)
}

func decodeRetainManifest(data []byte, l retainLaunch) (retainManifest, []retainDomain, error) {
	var m retainManifest
	fail := func(predicate string, err error) (retainManifest, []retainDomain, error) {
		return m, nil, retainLeaf("BD-DOMAIN:prepare:profile:manifest:"+predicate, err)
	}
	if len(data) > 65536 {
		return fail("closed:shape", errRetainCap)
	}
	root, err := decodeStrictObject(data, []string{"schema", "profile", "epoch", "owner_binding", "host_binding",
		"source_binding", "domains", "routes", "actors", "consumers", "recipe"})
	if err != nil {
		return fail("closed:shape", err)
	}
	for _, nested := range []struct {
		name string
		keys []string
	}{
		{"owner_binding", []string{"record", "reserved_bytes", "reserved_inodes", "exclusion"}},
		{"host_binding", []string{"host", "boot", "kernel", "mntns", "root"}},
		{"source_binding", []string{"pins", "artifacts", "exclusions", "native_state"}},
		{"consumers", []string{"required", "auxiliary"}},
		{"recipe", []string{"slots", "prepare", "positions", "workers", "window_seconds", "timed_calls", "warmups", "jobs", "demands"}},
	} {
		fields, err := decodeStrictObject(root[nested.name], nested.keys)
		if err != nil {
			return fail("closed:shape", err)
		}
		if nested.name == "source_binding" {
			var err error
			m.native, err = decodeRetainNativeState(fields["native_state"])
			if err != nil {
				return fail("closed:shape", err)
			}
		}
	}
	if json.Unmarshal(data, &m) != nil || !bytes.Equal(data, encodeJSON(m)) ||
		m.Schema != 1 || m.Profile != "native-containerd-overlayfs-v1" || len(m.Domains) != 11 {
		return fail("closed:shape", errors.New("manifest canonical"))
	}
	if len(m.SourceBinding.Artifacts) != 17 ||
		(m.SourceBinding.Artifacts[13][1] == retainHash([]byte(`"no-base"`))) == m.native.variants[5].present {
		return fail("closed:shape", errRetainIdentity)
	}
	if retainHash(data) != l.manifest {
		return m, nil, retainLeaf("BD-DOMAIN:prepare:manifest:hash:bytes:identity", errRetainIdentity)
	}
	if !retainOwnerToken(m.Epoch) || m.Epoch != l.epoch || m.OwnerBinding.Record != l.owner ||
		m.OwnerBinding.Exclusion != l.exclusion {
		return fail("owner:identity", errRetainIdentity)
	}
	if retainHash(encodeJSON(m.HostBinding)) != l.host || m.HostBinding.Kernel != "7.2.11-tkg-eevdf" ||
		!retainOwnerToken(m.HostBinding.Host) || len(m.HostBinding.Boot) != 36 {
		return fail("epoch:identity", errRetainIdentity)
	}
	if retainHash(encodeJSON(m.SourceBinding)) != l.source {
		return m, nil, retainLeaf("BD-AUTHORITY:prepare:launch:validate:expected:identity", errRetainIdentity)
	}
	pins := []string{"moby29.9.1", "buildkit0.34.0", "containerd2.4.2", "go-runc1.2.1", "runc1.5.2",
		"linux7.2.11-tkg-eevdf", "fsutil-83cac42c1c52", "go1.27.2"}
	artifacts := []string{"runner", "checker", "daemon", "runtime", "client", "receiver", "dockerfile", "frontend",
		"graph", "image", "inputs", "head", "query", "base", "source_dossiers", "configuration", "source_freeze"}
	exclusions := []string{"rootless", "host-network", "extra-exec", "hooks", "cdi", "privileged",
		"secrets", "ssh", "tmpfs-mount", "cache-mount", "plugins", "volumes", "emulation", "external-journal", "mmp", "resize"}
	if !bytes.Equal(encodeJSON(m.SourceBinding.Pins), encodeJSON(pins)) ||
		!bytes.Equal(encodeJSON(m.SourceBinding.Exclusions), encodeJSON(exclusions)) ||
		len(m.SourceBinding.Artifacts) != len(artifacts) {
		return fail("source:identity", errRetainIdentity)
	}
	for i, artifact := range m.SourceBinding.Artifacts {
		if artifact[0] != artifacts[i] || !validLowerHex(artifact[1], 64) {
			return fail("source:identity", errRetainIdentity)
		}
	}
	if m.SourceBinding.Artifacts[0][1] != l.runner || m.SourceBinding.Artifacts[1][1] != l.checker ||
		m.SourceBinding.Artifacts[8][1] != m.SourceBinding.Artifacts[9][1] ||
		m.SourceBinding.Artifacts[16][1] != m.SourceBinding.Artifacts[10][1] {
		return fail("source:identity", errRetainIdentity)
	}
	routes := [][2]string{{"daemon", "P"}, {"buildkit", "P"}, {"runtime", "H"}, {"daemon_temp", "P"}, {"client", "Q"},
		{"preparation", "Q"}, {"published", "R"}, {"checkpoint", "Wi"}, {"envelope", "Q"}, {"work", "Wi"},
		{"ipc", "MEM"}, {"network_payload", "P"}, {"network_runtime", "H"}, {"incidental", "H"}}
	actors := []string{"daemon", "builder", "runtime", "client", "receiver", "preparer", "acquisition", "worker", "retainer", "network", "kernel", "incidental"}
	required := []string{"children", "execution", "commit", "cache_save", "samples", "provenance", "history_complete",
		"image", "receive", "intended_bytes", "sync", "removal", "ack", "admission"}
	auxiliary := []string{"trace", "optimization_insert", "incidental_log", "network_release", "ref_release", "kernel_release"}
	if !bytes.Equal(encodeJSON(m.Routes), encodeJSON(routes)) {
		return m, nil, retainLeaf("BD-DOMAIN:prepare:profile:routes:coverage:complete", errRetainIdentity)
	}
	if !bytes.Equal(encodeJSON(m.Actors), encodeJSON(actors)) {
		return fail("actors:complete", errRetainIdentity)
	}
	if !bytes.Equal(encodeJSON(m.Consumers.Required), encodeJSON(required)) ||
		!bytes.Equal(encodeJSON(m.Consumers.Auxiliary), encodeJSON(auxiliary)) {
		return fail("consumers:complete", errRetainIdentity)
	}
	recipe := m.Recipe
	if len(recipe.Slots) != 7 || !bytes.Equal(encodeJSON(recipe.Prepare), []byte(`["host-redact","work"]`)) ||
		recipe.Positions != "20" || recipe.Workers != "131" || recipe.WindowSeconds != "120" ||
		recipe.TimedCalls != "54600" || recipe.Warmups != "10400" || recipe.Jobs != "1000" || !validLowerHex(recipe.Demands, 64) {
		return m, nil, retainLeaf("BD-DOMAIN:prepare:profile:recipe:whole:bounds", errRetainIdentity)
	}
	seenSlots := make(map[string]bool, 7)
	for _, slot := range recipe.Slots {
		if !retainOwnerToken(slot) || seenSlots[slot] {
			return m, nil, retainLeaf("BD-DOMAIN:prepare:profile:recipe:whole:bounds", errRetainIdentity)
		}
		seenSlots[slot] = true
	}
	if l.purpose == "acquire" && recipe.Slots[int(l.role[1]-'1')] != l.slot {
		return m, nil, retainLeaf("BD-AUTHORITY:prepare:launch:validate:expected:identity", errRetainIdentity)
	}
	domains := make([]retainDomain, 11)
	roots := make([]any, 11)
	for i, raw := range m.Domains {
		d, err := decodeRetainDomain(raw, i)
		if err != nil {
			return fail("closed:shape", err)
		}
		domains[i] = d
		roots[i] = []any{d.role, d.fd, d.root[0], d.root[1], d.root[2], d.root[3], d.root[4]}
		if d.lifetime[0] != l.owner {
			return m, nil, retainLeaf("BD-DOMAIN:prepare:domain:admit:lifetime:identity", errRetainIdentity)
		}
	}
	if retainHash(encodeJSON(roots)) != l.roots {
		return m, nil, retainLeaf("BD-DOMAIN:prepare:domain:root:object:identity", errRetainIdentity)
	}
	return m, domains, nil
}

type retainActionDisposition uint8

const (
	retainSettled retainActionDisposition = iota + 1
	retainHeldUntilExit
)

type retainActionPhase uint8

const (
	retainConstruction retainActionPhase = iota
	retainStart
	retainStdin
	retainCustodyRead
	retainDiagnosticRead
	retainOutput
	retainReporting
	retainWait
	retainClosure
	retainParentRelease
	retainRelease
	retainLaunchSetup
	retainOriginalRead
	retainOriginalWrite
	retainObservation
	retainActionPhases
)

type retainActionResult struct {
	data   []byte
	status int
	err    error
}

type retainActionOperation struct {
	started bool
	pending bool
	done    chan retainActionResult
	result  retainActionResult
}

type retainHeldInput struct {
	ops                          retainOps
	borrowed                     bool
	owner                        retainOwnerInput
	manifest                     retainManifest
	domains                      []retainDomain
	files                        [13]*os.File
	checker                      *os.File
	actions                      [retainActionPhases]retainActionOperation
	stdin                        io.Reader
	stdout, stderr               io.Writer
	cmd                          *exec.Cmd
	pipes                        [4]*retainPipe
	work, parent                 *os.File
	workRelay                    *os.File
	q                            [22]*os.File
	qWriter                      *os.File
	qWriters                     [19]*os.File
	qPath                        string
	qCall                        retainQCall
	qPipeline                    bool
	budget                       *retainBudget
	store                        *retainStore
	storeFile                    *os.File
	storeFileName, storeFileRole string
	frozen                       atomic.Bool
}

type retainQSlot struct {
	directory int
	name      string
	cap       int64
}

var retainQSlots = [...]retainQSlot{
	{0, "st", 3}, {0, "sp", 3}, {0, "hs", 3}, {0, "cs", 3},
	{0, "ds", 3}, {0, "dts", 3}, {0, "ts", 3}, {0, "drs", 4},
	{0, "dwhy", 5}, {0, "dseen", 4}, {0, "lst", 3}, {0, "mis", 2},
	{0, "cperr", 4096}, {0, "dd", 4096}, {0, "derr", 4096},
	{1, "terr", 4096}, {1, "oleaf", 262144}, {1, "oleaf.u", 262144},
	{2, "envelope", 8192},
}

// retainBaseWantedAccount is R + Wi + envelope + the shared-slot sum.
// The slot sum is K_B. Q counts that sum and the envelope bound again.
func retainBaseWantedAccount() (r, wi, envelope, slots, q, joint int64) {
	for _, slot := range retainQSlots {
		slots += slot.cap
	}
	envelope = retainQSlots[len(retainQSlots)-1].cap
	r = int64(retainMaxIdentity + retainMaxEventsBytes + 2*retainMaxTerminal)
	wi = int64(2 * retainMaxIdentity)
	q = slots + envelope
	joint = r + wi + envelope + slots
	return r, wi, envelope, slots, q, joint
}

func retainQFailure(emitter, predicate, check string, err error) error {
	return retainLeaf("BD-QCONTROL:diagnostic:control_slots:"+emitter+":"+predicate+":"+check, err)
}

func retainQStat(fd int, ops retainOps) (syscall.Stat_t, error) {
	stat := ops.fstat
	if stat == nil {
		stat = syscall.Fstat
	}
	var value syscall.Stat_t
	err := stat(fd, &value)
	return value, err
}

func (h *retainHeldInput) qStat(fd int, budget *retainBudget) (syscall.Stat_t, error) {
	if err := h.releaseReady(budget); err != nil {
		return syscall.Stat_t{}, err
	}
	return retainQStat(fd, h.ops)
}

func (h *retainHeldInput) qStatAt(fd int, name string, value *syscall.Stat_t, budget *retainBudget) error {
	if err := h.releaseReady(budget); err != nil {
		return err
	}
	return retainFstatAt(fd, name, value, h.ops)
}

func (h *retainHeldInput) qOpen(fd int, name string, flags int, mode os.FileMode, budget *retainBudget) (*os.File, error) {
	if err := h.releaseReady(budget); err != nil {
		return nil, err
	}
	return retainOpenAt(fd, name, flags, mode, h.ops)
}

func (h *retainHeldInput) qFlags(fd int, budget *retainBudget) (uintptr, error) {
	if err := h.releaseReady(budget); err != nil {
		return 0, err
	}
	return retainFcntl(uintptr(fd), syscall.F_GETFL, 0, h.ops)
}

func retainQMetadata(value syscall.Stat_t, directory bool, device uint64) bool {
	kind, mode := uint32(syscall.S_IFREG), uint32(0600)
	if directory {
		kind, mode = syscall.S_IFDIR, 0700
	}
	return value.Mode&syscall.S_IFMT == kind && value.Mode&07777 == mode &&
		value.Dev == device && value.Uid == uint32(os.Geteuid()) &&
		(directory || value.Nlink == 1)
}

func (h *retainHeldInput) qDescriptor(index int) (int, error) {
	if h.borrowed {
		return 20 + index, nil
	}
	return retainFileFD(h.q[index])
}

func (expected retainExpectedPublication) qSlotLimit(index int) int64 {
	if expected.m06() {
		switch index {
		case 16, 17:
			return 0
		case 18:
			return int64(expected.capacities().envelope)
		}
	}
	return retainQSlots[index].cap
}

func (expected retainExpectedPublication) qSlotLimits() [19]int64 {
	var limits [19]int64
	for index, slot := range retainQSlots {
		limits[index] = slot.cap
	}
	if expected.m06() {
		limits[16], limits[17] = 0, 0
		limits[18] = int64(expected.capacities().envelope)
	}
	return limits
}

func (h *retainHeldInput) createQNamespace(budget *retainBudget) error {
	if h.owner.expected.kind != retainExpectedAcquire {
		return retainLeaf("BD-AUTHORITY:prepare:context:validate:original_record:shape", errRetainIdentity)
	}
	limits := h.owner.expected.qSlotLimits()
	qfd, err := h.descriptor(3)
	if err != nil {
		return retainQFailure("open", "control_roots", "read", err)
	}
	root, err := h.qStat(qfd, budget)
	if err != nil {
		return retainQFailure("open", "control_roots", "read", err)
	}
	name := "boxset-dev-run." + h.owner.launch.origin
	h.qPath = filepath.Join(h.owner.roots[2], name)
	for i, leaf := range [...]string{name, "f", "diag"} {
		if err := h.releaseReady(budget); err != nil {
			return err
		}
		parent := qfd
		if i != 0 {
			parent, err = retainFileFD(h.q[0])
			if err != nil {
				return retainQFailure("open", "control_roots", "read", err)
			}
		}
		if err := syscall.Mkdirat(parent, leaf, 0700); err != nil {
			return retainQFailure("open", "control_roots", "read", err)
		}
		h.q[i], err = h.qOpen(parent, leaf, syscall.O_RDONLY|syscall.O_DIRECTORY, 0, budget)
		if err != nil {
			return retainQFailure("open", "control_roots", "read", err)
		}
		fd, err := retainFileFD(h.q[i])
		if err != nil {
			return retainQFailure("open", "control_roots", "read", err)
		}
		value, err := h.qStat(fd, budget)
		if err != nil {
			return retainQFailure("open", "control_roots", "read", err)
		}
		if !retainQMetadata(value, true, root.Dev) {
			return retainQFailure("validate", "fixed_inventory", "identity", errRetainIdentity)
		}
	}
	for i, slot := range retainQSlots {
		if limits[i] == 0 {
			continue
		}
		if err := h.releaseReady(budget); err != nil {
			return err
		}
		directory, err := retainFileFD(h.q[slot.directory])
		if err != nil {
			return retainQFailure("open", "control_roots", "read", err)
		}
		h.qWriter, err = h.qOpen(directory, slot.name, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL, 0600, budget)
		if err != nil {
			return retainQFailure("open", "rooted_slot", "read", err)
		}
		writerFD, err := retainFileFD(h.qWriter)
		if err != nil {
			return retainQFailure("open", "rooted_slot", "read", err)
		}
		created, err := h.qStat(writerFD, budget)
		if err != nil {
			return retainQFailure("open", "rooted_slot", "read", err)
		}
		if !retainQMetadata(created, false, root.Dev) || created.Size != 0 {
			return retainQFailure("validate", "fixed_inventory", "identity", errRetainIdentity)
		}
		if err := h.releaseReady(budget); err != nil {
			return err
		}
		closeErr := h.ops.release(h.qWriter)
		h.qWriter = nil
		if closeErr != nil {
			return retainQFailure("close", "written_slot", "status", closeErr)
		}
		h.q[i+3], err = h.qOpen(directory, slot.name, syscall.O_RDONLY, 0, budget)
		if err != nil {
			return retainQFailure("open", "rooted_slot", "read", err)
		}
		fd, err := retainFileFD(h.q[i+3])
		if err != nil {
			return retainQFailure("open", "rooted_slot", "read", err)
		}
		pinned, err := h.qStat(fd, budget)
		if err != nil {
			return retainQFailure("open", "rooted_slot", "read", err)
		}
		if pinned.Dev != created.Dev || pinned.Ino != created.Ino ||
			!retainQMetadata(pinned, false, root.Dev) || pinned.Size != 0 {
			return retainQFailure("validate", "fixed_inventory", "identity", errRetainIdentity)
		}
	}
	return nil
}

func (h *retainHeldInput) closeQ(budget *retainBudget) error {
	var failures []error
	for i := range h.qWriters {
		if h.qWriters[i] == nil {
			continue
		}
		if err := h.releaseReady(budget); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		failures = append(failures, h.closeQWriter(i))
	}
	if h.qWriter != nil {
		if err := h.releaseReady(budget); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		failures = append(failures, retainQFailure("close", "written_slot", "status", h.ops.release(h.qWriter)))
		h.qWriter = nil
	}
	for _, group := range [2][2]int{{3, len(h.q)}, {0, 3}} {
		for i := group[0]; i < group[1]; i++ {
			if h.q[i] == nil {
				continue
			}
			if err := h.releaseReady(budget); err != nil {
				return errors.Join(errors.Join(failures...), err)
			}
			predicate := "held_slot"
			if i < 3 {
				predicate = "control_roots"
			}
			failures = append(failures, retainQFailure("close", predicate, "status", h.ops.release(h.q[i])))
			h.q[i] = nil
		}
	}
	return errors.Join(failures...)
}

func (h *retainHeldInput) relayWork(fd int, budget *retainBudget) error {
	if h.workRelay != nil {
		return retainQFailure("reuse", "joined_generation", "status", errRetainIdentity)
	}
	if h.budget == nil {
		h.budget = budget
	}
	if err := h.releaseReady(budget); err != nil {
		return err
	}
	copyFD, err := retainFcntl(uintptr(fd), syscall.F_DUPFD_CLOEXEC, 0, h.ops)
	if err != nil {
		return retainLeaf("BD-AUTHORITY:execution:work:dup:relay_copy:status", err)
	}
	h.workRelay = os.NewFile(copyFD, "work-relay")
	return nil
}

type retainQPrior struct {
	reply   string
	exit    any
	closure string
}

type retainQSource struct {
	active, stage, phase string
	begin                *retainQPrior
	start, allowance     uint64
}

type retainQCall struct {
	raw, operation, lane, stage string
	generation, end             uint64
	previous                    *retainQPrior
	source                      retainQSource
	facts                       [10]string
	operands                    []string
}

func retainQCallError(err error) error {
	return retainLeaf("BD-QCONTROL:diagnostic:q_call:validate:operation:shape", err)
}

func retainQTuple(data json.RawMessage, size int) ([]json.RawMessage, error) {
	var values []json.RawMessage
	if json.Unmarshal(data, &values) != nil || len(values) != size {
		return nil, errRetainIdentity
	}
	return values, nil
}

func retainQExit(data json.RawMessage) (any, error) {
	if bytes.Equal(data, []byte(`"unknown"`)) {
		return "unknown", nil
	}
	var value int
	if json.Unmarshal(data, &value) != nil || value < 0 || value > 255 ||
		!bytes.Equal(data, []byte(strconv.Itoa(value))) {
		return nil, errRetainIdentity
	}
	return value, nil
}

func retainQPriorValue(data json.RawMessage, reply bool) (*retainQPrior, any, error) {
	if bytes.Equal(data, []byte("null")) {
		return nil, nil, nil
	}
	size := 2
	if reply {
		size = 3
	}
	fields, err := retainQTuple(data, size)
	if err != nil {
		return nil, nil, err
	}
	value := &retainQPrior{}
	offset := 0
	if reply {
		if json.Unmarshal(fields[0], &value.reply) != nil || len(value.reply) == 0 ||
			len(value.reply) > 4096 || !utf8.ValidString(value.reply) || strings.ContainsAny(value.reply, "\r\n") {
			return nil, nil, errRetainIdentity
		}
		offset = 1
	}
	value.exit, err = retainQExit(fields[offset])
	if err != nil || json.Unmarshal(fields[offset+1], &value.closure) != nil ||
		(value.closure != "closed" && value.closure != "unknown") {
		return nil, nil, errRetainIdentity
	}
	if reply {
		return value, [3]any{value.reply, value.exit, value.closure}, nil
	}
	return value, [2]any{value.exit, value.closure}, nil
}

func decodeRetainQCall(raw string) (retainQCall, error) {
	var call retainQCall
	fail := func(err error) (retainQCall, error) { return call, retainQCallError(err) }
	if len(raw) == 0 || len(raw) > 16384 || !utf8.ValidString(raw) || strings.ContainsAny(raw, "\r\n") {
		return fail(errRetainCap)
	}
	fields, err := retainQTuple(json.RawMessage(raw), 7)
	if err != nil || !bytes.Equal(fields[0], []byte(`"qcall1"`)) ||
		json.Unmarshal(fields[1], &call.operation) != nil || json.Unmarshal(fields[2], &call.lane) != nil {
		return fail(errRetainIdentity)
	}
	var generation string
	if json.Unmarshal(fields[3], &generation) != nil {
		return fail(errRetainIdentity)
	}
	call.generation, err = retainUnsigned(generation)
	if err != nil || call.generation == 0 || (call.lane != "main" && call.lane != "sampler") ||
		(call.lane == "sampler" && call.operation != "overlap") {
		return fail(errRetainIdentity)
	}
	var previous any
	call.previous, previous, err = retainQPriorValue(fields[4], true)
	if err != nil || (call.generation == 1) != (call.previous == nil) {
		return fail(errRetainIdentity)
	}
	source, err := retainQTuple(fields[6], 6)
	if err != nil {
		return fail(err)
	}
	var start, allowance string
	if json.Unmarshal(source[0], &call.source.active) != nil ||
		json.Unmarshal(source[1], &call.source.stage) != nil ||
		json.Unmarshal(source[2], &call.source.phase) != nil ||
		json.Unmarshal(source[4], &start) != nil || json.Unmarshal(source[5], &allowance) != nil {
		return fail(errRetainIdentity)
	}
	if call.source.active != "0" && call.source.active != "1" {
		return fail(errRetainIdentity)
	}
	switch call.source.stage {
	case "static", "before", "during_live", "during_final", "after":
	default:
		return fail(errRetainIdentity)
	}
	var begin any
	call.source.begin, begin, err = retainQPriorValue(source[3], false)
	if err != nil {
		return fail(err)
	}
	switch call.source.phase {
	case "before_begin":
	case "after_begin":
		if call.source.begin == nil || call.source.begin.exit != 0 || call.source.begin.closure != "closed" {
			return fail(errRetainIdentity)
		}
	default:
		return fail(errRetainIdentity)
	}
	call.source.start, err = retainUnsigned(start)
	if err != nil {
		return fail(err)
	}
	call.source.allowance, err = retainUnsigned(allowance)
	if err != nil || call.source.allowance == 0 {
		return fail(errRetainIdentity)
	}
	var encodedOperands any
	if call.operation == "encode" {
		operands, err := retainQTuple(fields[5], 3)
		var end string
		if err != nil || json.Unmarshal(operands[0], &call.stage) != nil ||
			json.Unmarshal(operands[2], &end) != nil {
			return fail(errRetainIdentity)
		}
		facts, err := retainQTuple(operands[1], 10)
		if err != nil {
			return fail(err)
		}
		for i := range facts {
			if json.Unmarshal(facts[i], &call.facts[i]) != nil {
				return fail(errRetainIdentity)
			}
			if i < 7 {
				if _, err := retainUnsigned(call.facts[i]); err != nil {
					return fail(err)
				}
			} else if i < 9 {
				if call.facts[i] != "true" && call.facts[i] != "false" {
					return fail(errRetainIdentity)
				}
			} else if call.facts[i] != "0" && call.facts[i] != "1" {
				return fail(errRetainIdentity)
			}
		}
		if call.stage != "before" && call.stage != "during" && call.stage != "after" {
			return fail(errRetainIdentity)
		}
		call.end, err = retainUnsigned(end)
		if err != nil {
			return fail(err)
		}
		encodedOperands = [3]any{call.stage, call.facts, end}
	} else {
		var size int
		switch call.operation {
		case "attach":
			size = 5
		case "overlap":
			size = 7
		case "diagnostic":
			size = 2
		case "sample":
			size = 4
		default:
			return fail(errRetainIdentity)
		}
		operands, err := retainQTuple(fields[5], size)
		if err != nil {
			return fail(err)
		}
		call.operands = make([]string, size)
		for i, field := range operands {
			if json.Unmarshal(field, &call.operands[i]) != nil || strings.ContainsRune(call.operands[i], 0) {
				return fail(errRetainIdentity)
			}
		}
		call.end, err = retainUnsigned(call.operands[size-1])
		if err != nil {
			return fail(err)
		}
		switch call.operation {
		case "attach":
			if !validLowerHex(call.operands[0], 64) || !validRetainRun(call.operands[1]) ||
				!validRetainImage(call.operands[2]) {
				return fail(errRetainIdentity)
			}
			cap, err := retainUnsigned(call.operands[3])
			if err != nil || cap == 0 || cap > 262144 {
				return fail(errRetainCap)
			}
		case "overlap":
			call.stage = call.operands[0]
			if call.stage != "before" && call.stage != "during_live" && call.stage != "during_final" && call.stage != "after" {
				return fail(errRetainIdentity)
			}
			if len(strings.Fields(call.operands[1])) == 0 || !retainCPUIndices(call.operands[1]) ||
				!retainCPUIndices(call.operands[2]) || !validLowerHex(call.operands[3], 64) ||
				!retainPrivatePath(call.operands[4]) || !retainPrivatePath(call.operands[5]) {
				return fail(errRetainIdentity)
			}
		case "diagnostic":
			if !validLowerHex(call.operands[0], 64) {
				return fail(errRetainIdentity)
			}
		case "sample":
			index, err := retainUnsigned(call.operands[1])
			if err != nil || index == 0 || !validLowerHex(call.operands[2], 64) {
				return fail(errRetainIdentity)
			}
			if _, _, _, err := retainSampleSelection(call.operands[0], index); err != nil {
				return fail(err)
			}
		}
		encodedOperands = call.operands
	}
	if call.end == 0 {
		return fail(errRetainIdentity)
	}
	canonical := encodeJSON([7]any{"qcall1", call.operation, call.lane, generation, previous, encodedOperands,
		[6]any{call.source.active, call.source.stage, call.source.phase, begin, start, allowance}})
	if !bytes.Equal([]byte(raw), canonical) {
		return fail(errRetainIdentity)
	}
	call.raw = raw
	return call, nil
}

func retainCPUIndices(value string) bool {
	if strings.Trim(value, " 0123456789") != "" {
		return false
	}
	for _, item := range strings.Fields(value) {
		if _, err := retainUnsigned(item); err != nil || len(item) > 4 {
			return false
		}
	}
	return true
}

func retainSampleSelection(write string, index uint64) (name string, cap, streamCap int64, err error) {
	switch {
	case write == "docs/spikes/issue-drafts":
		switch index {
		case 1:
			return "s5-admission.md", 65536, 262144, nil
		case 2:
			return "s5-tools.md", 65536, 262144, nil
		}
	case strings.HasPrefix(write, "docs/spikes/data/"):
		if index == 1 && validRetainRun(strings.TrimPrefix(write, "docs/spikes/data/")) {
			return "samples.jsonl", 33554432, 33751040, nil
		}
	case strings.HasPrefix(write, "internal/outbound/testdata/fixtures/"):
		set := strings.TrimPrefix(write, "internal/outbound/testdata/fixtures/")
		if index == 1 && len(set) > 0 && len(set) <= 32 && strings.Trim(set, "abcdefghijklmnopqrstuvwxyz0123456789-") == "" {
			return "exchanges.json", 8388608, 8585216, nil
		}
	}
	return "", 0, 0, errRetainIdentity
}

func retainRoleKey(key string) bool {
	if strings.HasPrefix(key, "DR_") || strings.HasPrefix(key, "TAR_") {
		return true
	}
	switch key {
	case "BOXSET_BENCH_Q_CALL", "BOXSET_BENCH_Q_LAUNCH", retainBudgetEnv,
		"T", "STAGE", "RUNID", "IMG", "INPUTS", "HAVE_BENCHDATA",
		"TOPO_CPUS", "TOPO_CORES", "TOPO_TPC", "TOPO_SIBOUT", "TOPO_NUMA",
		"FACT_MEM", "FACT_SWAP", "FACT_CPUSET", "FACT_RO",
		"BENCHLIST", "TOPO_SIBLIST", "CID", "PROCROOT", "SYSROOT":
		return true
	}
	return false
}

type retainRoleBinding struct {
	key, a, b, c string
	number       int64
}

func (v *retainRoleBinding) matches(value string) bool {
	if v.number != 0 {
		n, err := retainUnsigned(value)
		return err == nil && n == uint64(v.number)
	}
	if len(value) != len(v.a)+len(v.b)+len(v.c) || !strings.HasPrefix(value, v.a) {
		return false
	}
	value = value[len(v.a):]
	return strings.HasPrefix(value, v.b) && value[len(v.b):] == v.c
}

func (h *retainHeldInput) roleBindings(role string, call retainQCall, identity retainIdentity,
	d, r string, envelopeCap int64, values *[15]retainRoleBinding) (int, error) {
	if err := h.owner.expected.matches(identity); err != nil {
		return 0, err
	}
	count := 0
	add := func(key, value string) {
		values[count] = retainRoleBinding{key: key, a: value}
		count++
	}
	path := func(key, suffix, name string) {
		values[count] = retainRoleBinding{key: key, a: h.qPath, b: suffix, c: name}
		count++
	}
	switch role {
	case "encode-awk":
		if call.operation != "encode" || !retainPrivatePath(h.qPath) {
			return 0, retainQCallError(errRetainIdentity)
		}
		add("T", h.qPath)
		add("STAGE", call.stage)
		add("RUNID", identity.Run)
		add("IMG", identity.Image)
		add("INPUTS", identity.Inputs)
		add("HAVE_BENCHDATA", call.facts[9])
		for i, name := range [...]string{"TOPO_CPUS", "TOPO_CORES", "TOPO_TPC", "TOPO_SIBOUT", "TOPO_NUMA",
			"FACT_MEM", "FACT_SWAP", "FACT_CPUSET", "FACT_RO"} {
			add(name, call.facts[i])
		}
	case "overlap-awk":
		if call.operation != "overlap" || len(call.operands) != 7 || !retainPrivatePath(h.qPath) {
			return 0, retainQCallError(errRetainIdentity)
		}
		add("T", h.qPath)
		for i, name := range [...]string{"BENCHLIST", "TOPO_SIBLIST", "CID", "PROCROOT", "SYSROOT"} {
			add(name, call.operands[i+1])
		}
	case "listing", "callback":
		var name string
		var cap int64
		if call.operation == "diagnostic" {
			if envelopeCap != int64(h.owner.expected.capacities().envelope) {
				return 0, retainQCallError(errRetainIdentity)
			}
			name, cap = "closure-diagnostic.json", envelopeCap
		} else if call.operation == "sample" && len(call.operands) == 4 {
			index, err := retainUnsigned(call.operands[1])
			if err != nil {
				return 0, retainQCallError(err)
			}
			name, cap, _, err = retainSampleSelection(call.operands[0], index)
			if err != nil {
				return 0, retainQCallError(err)
			}
		} else {
			return 0, retainQCallError(errRetainIdentity)
		}
		add("DR_NAME", name)
		if role == "callback" {
			if !retainPrivatePath(h.qPath) || h.owner.launch.raw == "" || call.raw == "" {
				return 0, retainQCallError(errRetainIdentity)
			}
			add("BOXSET_BENCH_Q_CALL", call.raw)
			add("BOXSET_BENCH_Q_LAUNCH", h.owner.launch.raw)
			values[count] = retainRoleBinding{key: retainBudgetEnv, a: d, b: ":", c: r}
			count++
			values[count] = retainRoleBinding{key: "DR_CAP", number: cap}
			count++
			add("DR_R", "/proc/self/fd/4")
			path("DR_WHY", "/dwhy", "")
			path("DR_SEEN", "/dseen", "")
			path("DR_RS", "/drs", "")
			if call.operation == "diagnostic" {
				path("DR_OUT", "/diag/envelope", "")
			} else {
				path("DR_OUT", "/p/", name)
			}
		}
	default:
		return 0, retainQCallError(errRetainIdentity)
	}
	return count, nil
}

func (h *retainHeldInput) roleEnvironment(role string, call retainQCall, identity retainIdentity,
	base []string, d, r string, envelopeCap int64) ([]string, error) {
	var values [15]retainRoleBinding
	count, err := h.roleBindings(role, call, identity, d, r, envelopeCap, &values)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(base)+count+1)
	for _, entry := range base {
		key, _, ok := strings.Cut(entry, "=")
		if ok && !retainRoleKey(key) && key != "BOXSET_BENCH_ORIGINAL_CONTEXT7" {
			result = append(result, entry)
		}
	}
	result = append(result, "BOXSET_BENCH_ORIGINAL_CONTEXT7="+h.owner.expected.raw)
	for i := range count {
		value := &values[i]
		if value.number != 0 {
			var digits [20]byte
			text := strconv.AppendInt(digits[:0], value.number, 10)
			var entry strings.Builder
			entry.Grow(len(value.key) + 1 + len(text))
			entry.WriteString(value.key)
			entry.WriteByte('=')
			entry.Write(text)
			result = append(result, entry.String())
		} else {
			result = append(result, value.key+"="+value.a+value.b+value.c)
		}
	}
	return result, nil
}

type retainGNUValues struct {
	fileType, name, size string
}

func (h *retainHeldInput) validateRoleEnvironment(role string, call retainQCall, environ []string,
	d, r string) (retainGNUValues, error) {
	var gnu retainGNUValues
	var values [15]retainRoleBinding
	count, err := h.roleBindings(role, call, h.owner.expected.identity, d, r,
		int64(h.owner.expected.capacities().envelope), &values)
	if err != nil {
		return gnu, err
	}
	var seen [15]bool
	var gnuSeen [3]bool
	contextSeen := false
	for _, entry := range environ {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			if retainRoleKey(entry) || entry == "BOXSET_BENCH_ORIGINAL_CONTEXT7" {
				return gnu, retainQCallError(errRetainIdentity)
			}
			continue
		}
		if key == "BOXSET_BENCH_ORIGINAL_CONTEXT7" {
			if contextSeen || value != h.owner.expected.raw {
				return gnu, retainQCallError(errRetainIdentity)
			}
			contextSeen = true
			continue
		}
		if strings.HasPrefix(key, "TAR_") {
			if role != "callback" {
				return gnu, retainQCallError(errRetainIdentity)
			}
			index := -1
			switch key {
			case "TAR_FILETYPE":
				index, gnu.fileType = 0, value
			case "TAR_REALNAME":
				index, gnu.name = 1, value
			case "TAR_SIZE":
				index, gnu.size = 2, value
			}
			// Only the three original GNU inputs participate in callback predicates.
			if index >= 0 {
				if gnuSeen[index] {
					return gnu, retainQCallError(errRetainIdentity)
				}
				gnuSeen[index] = true
			}
			continue
		}
		if !retainRoleKey(key) {
			continue
		}
		found := false
		for i := range count {
			if key == values[i].key {
				if seen[i] || !values[i].matches(value) {
					return gnu, retainQCallError(errRetainIdentity)
				}
				seen[i], found = true, true
				break
			}
		}
		if !found {
			return gnu, retainQCallError(errRetainIdentity)
		}
	}
	if !contextSeen {
		return gnu, retainQCallError(errRetainIdentity)
	}
	for _, present := range seen[:count] {
		if !present {
			return gnu, retainQCallError(errRetainIdentity)
		}
	}
	if role == "callback" {
		for _, present := range gnuSeen {
			if !present {
				return gnu, retainQCallError(errRetainIdentity)
			}
		}
	}
	return gnu, nil
}

func retainQSameObject(a, b syscall.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode &&
		a.Uid == b.Uid && a.Gid == b.Gid && a.Nlink == b.Nlink
}

func (h *retainHeldInput) validateQNamespace(limits [19]int64, budget *retainBudget) error {
	if h.owner.expected.kind != retainExpectedAcquire {
		return retainLeaf("BD-AUTHORITY:prepare:context:validate:original_record:shape", errRetainIdentity)
	}
	if limits != h.owner.expected.qSlotLimits() {
		return retainQFailure("validate", "retained_bytes", "bounds", errRetainCap)
	}
	qfd, err := h.descriptor(3)
	if err != nil {
		return retainQFailure("open", "control_roots", "read", err)
	}
	root, err := h.qStat(qfd, budget)
	if err != nil {
		return retainQFailure("open", "control_roots", "read", err)
	}
	name := "boxset-dev-run." + h.owner.launch.origin
	var directories [3]syscall.Stat_t
	for i := range directories {
		if err := h.releaseReady(budget); err != nil {
			return err
		}
		fd, err := h.qDescriptor(i)
		if err != nil {
			return retainQFailure("open", "control_roots", "read", err)
		}
		directories[i], err = h.qStat(fd, budget)
		if err != nil {
			return retainQFailure("open", "control_roots", "read", err)
		}
		if !retainQMetadata(directories[i], true, root.Dev) || directories[i].Nlink < 2 {
			return retainQFailure("validate", "fixed_inventory", "identity", errRetainIdentity)
		}
		parent, leaf := qfd, name
		if i != 0 {
			parent, err = h.qDescriptor(0)
			if err != nil {
				return retainQFailure("open", "control_roots", "read", err)
			}
			leaf = [...]string{"", "f", "diag"}[i]
		}
		var named syscall.Stat_t
		if err := h.qStatAt(parent, leaf, &named, budget); err != nil {
			return retainQFailure("open", "control_roots", "read", err)
		}
		if !retainQSameObject(named, directories[i]) {
			return retainQFailure("validate", "fixed_inventory", "identity", errRetainIdentity)
		}
		if h.borrowed {
			h.q[i], err = h.qOpen(fd, ".", syscall.O_RDONLY|syscall.O_DIRECTORY, 0, budget)
			if err != nil {
				return retainQFailure("open", "control_roots", "read", err)
			}
		}
	}
	for i, slot := range retainQSlots {
		if limits[i] == 0 {
			continue
		}
		if limits[i] != slot.cap && (i != 18 || limits[i] != 974847) {
			return retainQFailure("validate", "retained_bytes", "bounds", errRetainCap)
		}
		if err := h.releaseReady(budget); err != nil {
			return err
		}
		fd, err := h.qDescriptor(i + 3)
		if err != nil {
			return retainQFailure("open", "rooted_slot", "read", err)
		}
		pinned, err := h.qStat(fd, budget)
		if err != nil {
			return retainQFailure("open", "rooted_slot", "read", err)
		}
		directory, err := h.qDescriptor(slot.directory)
		if err != nil {
			return retainQFailure("open", "control_roots", "read", err)
		}
		var named syscall.Stat_t
		if err := h.qStatAt(directory, slot.name, &named, budget); err != nil {
			return retainQFailure("open", "rooted_slot", "read", err)
		}
		flags, err := h.qFlags(fd, budget)
		if err != nil {
			return retainQFailure("open", "rooted_slot", "read", err)
		}
		if !retainQMetadata(pinned, false, root.Dev) || !retainQSameObject(named, pinned) ||
			flags&syscall.O_ACCMODE != syscall.O_RDONLY || pinned.Size < 0 || named.Size < 0 {
			return retainQFailure("validate", "fixed_inventory", "identity", errRetainIdentity)
		}
		if pinned.Size > limits[i] || named.Size > limits[i] {
			return retainQFailure("validate", "retained_bytes", "bounds", errRetainCap)
		}
	}
	fd, err := h.qDescriptor(0)
	if err != nil {
		return retainQFailure("open", "control_roots", "read", err)
	}
	readlink := h.ops.readlink
	if readlink == nil {
		readlink = syscall.Readlink
	}
	var target [4097]byte
	lookup := "/proc/self/fd/" + strconv.Itoa(fd)
	if err := h.releaseReady(budget); err != nil {
		return err
	}
	n, err := readlink(lookup, target[:])
	if err != nil {
		return retainQFailure("open", "control_roots", "read", err)
	}
	if n < 1 || n >= len(target) {
		return retainQFailure("validate", "fixed_inventory", "identity", errRetainCap)
	}
	path := string(target[:n])
	if !retainPrivatePath(path) || filepath.Base(path) != name {
		return retainQFailure("validate", "fixed_inventory", "identity", errRetainIdentity)
	}
	h.qPath = path
	return nil
}

func (h *retainHeldInput) openQWriter(index int, limit int64, budget *retainBudget) (*os.File, error) {
	if index < 0 || index >= len(retainQSlots) {
		return nil, retainQCallError(errRetainIdentity)
	}
	slot := retainQSlots[index]
	if limit == 0 || limit != h.owner.expected.qSlotLimit(index) {
		return nil, retainQFailure("validate", "retained_bytes", "bounds", errRetainCap)
	}
	if h.qWriters[index] != nil {
		return nil, retainQFailure("reuse", "joined_generation", "status", errRetainIdentity)
	}
	if err := h.releaseReady(budget); err != nil {
		return nil, err
	}
	directory, err := h.qDescriptor(slot.directory)
	if err != nil {
		return nil, retainQFailure("open", "control_roots", "read", err)
	}
	file, err := h.qOpen(directory, slot.name, syscall.O_WRONLY, 0, budget)
	h.qWriters[index] = file
	if err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	fd, err := retainFileFD(file)
	if err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	if err := h.releaseReady(budget); err != nil {
		return nil, err
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, retainQFailure("lock", "sole_writer", "status", err)
	}
	pinFD, err := h.qDescriptor(index + 3)
	if err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	pinned, err := h.qStat(pinFD, budget)
	if err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	opened, err := h.qStat(fd, budget)
	if err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	var named syscall.Stat_t
	if err := h.qStatAt(directory, slot.name, &named, budget); err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	if !retainQMetadata(pinned, false, opened.Dev) || !retainQSameObject(pinned, opened) ||
		!retainQSameObject(named, opened) || opened.Size < 0 || pinned.Size < 0 || named.Size < 0 {
		return nil, retainQFailure("validate", "fixed_inventory", "identity", errRetainIdentity)
	}
	if opened.Size > limit || pinned.Size > limit || named.Size > limit {
		return nil, retainQFailure("validate", "retained_bytes", "bounds", errRetainCap)
	}
	return file, nil
}

func (h *retainHeldInput) closeQWriter(index int) error {
	file := h.qWriters[index]
	if file == nil {
		return nil
	}
	if err := h.releaseReady(h.budget); err != nil {
		return err
	}
	err := h.ops.release(file)
	h.qWriters[index] = nil
	return retainQFailure("close", "written_slot", "status", err)
}

func (h *retainHeldInput) writeQRecord(index int, limit int64, data []byte, budget *retainBudget) error {
	if index < 0 || index >= len(h.qWriters) {
		return retainQCallError(errRetainIdentity)
	}
	if h.qWriters[index] != nil {
		return retainQFailure("reuse", "joined_generation", "status", errRetainIdentity)
	}
	if int64(len(data)) > limit {
		return retainQFailure("validate", "retained_bytes", "bounds", errRetainCap)
	}
	file, err := h.openQWriter(index, limit, budget)
	if err == nil {
		if err = h.releaseReady(budget); err == nil {
			err = file.Truncate(0)
		}
		if err == nil {
			err = h.writeFile(file, data, budget)
		}
		err = retainQFailure("write", "complete_record", "write", err)
	}
	if h.qWriters[index] == nil {
		return err
	}
	if ready := h.releaseReady(budget); ready != nil {
		return errors.Join(err, ready)
	}
	return errors.Join(err, h.closeQWriter(index))
}

func (h *retainHeldInput) readQRecord(index int, limit int64, budget *retainBudget) ([]byte, error) {
	if index < 0 || index >= len(retainQSlots) {
		return nil, retainQCallError(errRetainIdentity)
	}
	slot := retainQSlots[index]
	if limit == 0 || limit != h.owner.expected.qSlotLimit(index) {
		return nil, retainQFailure("validate", "retained_bytes", "bounds", errRetainCap)
	}
	if h.qWriters[index] != nil {
		return nil, retainQFailure("reuse", "joined_generation", "status", errRetainIdentity)
	}
	if err := h.releaseReady(budget); err != nil {
		return nil, err
	}
	fd, err := h.qDescriptor(index + 3)
	if err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	directory, err := h.qDescriptor(slot.directory)
	if err != nil {
		return nil, retainQFailure("open", "control_roots", "read", err)
	}
	before, err := h.qStat(fd, budget)
	if err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	var named syscall.Stat_t
	if err := h.qStatAt(directory, slot.name, &named, budget); err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	parent, err := h.qStat(directory, budget)
	if err != nil {
		return nil, retainQFailure("open", "control_roots", "read", err)
	}
	flags, err := h.qFlags(fd, budget)
	if err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	if !retainQMetadata(before, false, parent.Dev) || !retainQSameObject(before, named) ||
		flags&syscall.O_ACCMODE != syscall.O_RDONLY || before.Size < 0 || named.Size != before.Size {
		return nil, retainQFailure("validate", "fixed_inventory", "identity", errRetainIdentity)
	}
	if before.Size > limit {
		return nil, retainQFailure("validate", "retained_bytes", "bounds", errRetainCap)
	}
	data := make([]byte, int(before.Size))
	pread := h.ops.pread
	if pread == nil {
		pread = syscall.Pread
	}
	for offset := 0; offset < len(data); {
		if err := h.releaseReady(budget); err != nil {
			return nil, err
		}
		n, err := pread(fd, data[offset:], int64(offset))
		if err == nil && (n <= 0 || n > len(data)-offset) {
			err = io.ErrNoProgress
		}
		if err != nil {
			return nil, retainQFailure("read", "bounded_input", "read", err)
		}
		offset += n
	}
	after, err := h.qStat(fd, budget)
	if err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	if err := h.qStatAt(directory, slot.name, &named, budget); err != nil {
		return nil, retainQFailure("open", "rooted_slot", "read", err)
	}
	after.Atim = before.Atim
	named.Atim = before.Atim
	if before != after || before != named {
		return nil, retainQFailure("validate", "fixed_inventory", "identity", errRetainIdentity)
	}
	if err := h.releaseReady(budget); err != nil {
		return nil, err
	}
	return data, nil
}

func retainQWriteSlot(name string) int {
	switch name {
	case "drs":
		return 7
	case "dwhy":
		return 8
	case "dseen":
		return 9
	case "envelope":
		return 18
	}
	return -1
}

func (h *retainHeldInput) writeQOnce(index int, data []byte, budget *retainBudget) (result error) {
	file, err := h.openQWriter(index, h.owner.expected.qSlotLimit(index), budget)
	defer func() {
		if h.qWriters[index] == nil {
			return
		}
		if ready := h.releaseReady(budget); ready != nil {
			result = errors.Join(result, ready)
			return
		}
		result = errors.Join(result, h.closeQWriter(index))
	}()
	if err != nil {
		return err
	}
	fd, err := h.qDescriptor(index + 3)
	if err != nil {
		return retainQFailure("open", "rooted_slot", "read", err)
	}
	value, err := h.qStat(fd, budget)
	if err != nil {
		return retainQFailure("open", "rooted_slot", "read", err)
	}
	if value.Size != 0 {
		return retainQFailure("reuse", "joined_generation", "status", errRetainIdentity)
	}
	if err := h.releaseReady(budget); err != nil {
		return err
	}
	pread := h.ops.pread
	if pread == nil {
		pread = syscall.Pread
	}
	var detection [1]byte
	n, err := pread(fd, detection[:], 0)
	if err != nil && err != io.EOF {
		return retainQFailure("read", "bounded_input", "read", err)
	}
	if n != 0 {
		return retainQFailure("reuse", "joined_generation", "status", errRetainIdentity)
	}
	return retainQFailure("write", "complete_record", "write", h.writeFile(file, data, budget))
}

func (h *retainHeldInput) claimQCallback(budget *retainBudget) error {
	why, err := h.readQRecord(8, 5, budget)
	if err != nil {
		return err
	}
	if len(why) != 0 {
		return retainQFailure("reuse", "joined_generation", "status", errRetainIdentity)
	}
	return h.writeQOnce(9, []byte("ran\n"), budget)
}

func (h *retainHeldInput) writeQSlot(name string, data []byte, budget *retainBudget) error {
	index := retainQWriteSlot(name)
	if index < 0 || h.owner.launch.purpose != "acquire" || h.qCall.raw == "" ||
		(h.qCall.operation != "diagnostic" && h.qCall.operation != "sample") ||
		(name == "envelope" && h.qCall.operation != "diagnostic") {
		return retainQCallError(errRetainIdentity)
	}
	limit := h.owner.expected.qSlotLimit(index)
	if int64(len(data)) > limit {
		return retainQFailure("validate", "retained_bytes", "bounds", errRetainCap)
	}
	switch name {
	case "dseen":
		if string(data) != "ran\n" {
			return retainQCallError(errRetainIdentity)
		}
		return h.claimQCallback(budget)
	case "dwhy":
		if string(data) != "type\n" && string(data) != "size\n" {
			return retainQCallError(errRetainIdentity)
		}
	case "drs":
		if len(data) < 2 || data[len(data)-1] != '\n' {
			return retainQCallError(errRetainIdentity)
		}
		status, err := retainUnsigned(string(data[:len(data)-1]))
		if err != nil || status > 255 {
			return retainQCallError(errRetainIdentity)
		}
	}
	seen, err := h.readQRecord(9, 4, budget)
	if err != nil {
		return err
	}
	if name == "dwhy" && len(seen) != 0 || name != "dwhy" && string(seen) != "ran\n" {
		return retainQFailure("reuse", "joined_generation", "status", errRetainIdentity)
	}
	return h.writeQOnce(index, data, budget)
}

func (h *retainHeldInput) qFailureDirectory(budget *retainBudget) (string, error) {
	root, err := h.descriptor(4)
	if err != nil {
		return "", retainLeaf(retainOpenLeaf(err), err)
	}
	if err := h.releaseReady(budget); err != nil {
		return "", err
	}
	var parent syscall.Stat_t
	if err := retainFstatAt(root, h.owner.launch.run, &parent, h.ops); err != nil {
		return "", retainLeaf(retainOpenLeaf(err), err)
	}
	if parent.Mode&syscall.S_IFMT != syscall.S_IFDIR || parent.Mode&07777 != 0700 ||
		int(parent.Uid) != os.Geteuid() || parent.Nlink < 2 {
		return "", retainLeaf(retainOpenLeaf(errRetainIdentity), errRetainIdentity)
	}
	return "/proc/self/fd/" + strconv.Itoa(root) + "/" + h.owner.launch.run + "/diagnostics", nil
}

func (h *retainHeldInput) recordQFailure(failure error, environ []string, budget *retainBudget) (result error) {
	if failure == nil || h.qCall.source.phase != "after_begin" {
		return nil
	}
	if joined, ok := failure.(interface{ Unwrap() []error }); ok {
		for _, part := range joined.Unwrap() {
			if err := h.recordQFailure(part, environ, budget); err != nil {
				return err
			}
		}
		return nil
	}
	leaf, ok := lookupRetention(retainReachedLeaf(failure))
	if !ok {
		return nil
	}
	dir, err := h.qFailureDirectory(budget)
	if err != nil {
		return err
	}
	store, err := h.openRetainStore(dir)
	if err != nil {
		return retainLeaf(retainOpenLeaf(err), err)
	}
	defer func() { result = errors.Join(result, store.close()) }()
	identity, err := store.identity()
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	terminal, _, err := store.terminal()
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	if terminal.State != "in_flight" {
		return retainLeaf("BD-RETAIN-WRITE:retention:events:validate:incoming:shape", errRetainIdentity)
	}
	journal, err := store.walkEvents(nil)
	if err != nil {
		return err
	}
	selected, reason := "failed", "observation_failed"
	if leaf.Resource == "foreign_tasks" {
		selected, reason = "ineligible", "ineligible_observation"
	}
	ordinal := journal.count + 1
	event := retainEvent{Schema: retainSchema, Attempt: identity.Attempt, Seq: ordinal,
		BoundaryID: leaf.ID(), Stage: leaf.Stage, Resource: leaf.Resource, Emitter: leaf.Emitter,
		Predicate: leaf.Predicate, Check: leaf.Check, Family: "observation",
		Outcome: retainObservationOutcome(leaf.ID(), leaf.Check, selected), OriginalExit: exitValue{Value: 0},
		ProducerExit: exitValue{Unavailable: true}, SinkExit: exitValue{Unavailable: true},
		Observation: ordinal, Operation: ordinal, Completed: ordinal, Reason: safeRetainReason(reason, environ)}
	return store.appendEventAfter(event, identity, &journal)
}

func retainQWriteAction(args, environ []string, stdin io.Reader, stdout, stderr io.Writer,
	ops retainOps, expected retainExpectedPublication) int {
	held := &retainHeldInput{ops: ops, borrowed: true, stdin: stdin, stdout: stdout, stderr: stderr}
	if len(args) < 3 {
		return 1
	}
	budget, err := retainHelperDeclaration(held, args[:3], environ, expected)
	if err != nil || budget == nil {
		return held.finish(retainSettled, budget, err)
	}
	if len(args) != 5 || held.owner.launch.purpose != "acquire" ||
		expected.kind != retainExpectedAcquire || retainQWriteSlot(args[4]) < 0 {
		return held.finish(retainSettled, budget, retainQCallError(errRetainIdentity))
	}
	call, err := decodeRetainQCall(args[3])
	if err == nil && call.operation != "diagnostic" && call.operation != "sample" {
		err = retainQCallError(errRetainIdentity)
	}
	if err == nil {
		err = held.bindQCall(call, budget, 6000, false)
	}
	if err != nil {
		return held.finish(retainSettled, budget, err)
	}
	for _, entry := range environ {
		key, _, present := strings.Cut(entry, "=")
		if retainRoleKey(key) && (key != retainBudgetEnv || !present) ||
			!present && key == "BOXSET_BENCH_ORIGINAL_CONTEXT7" {
			return held.finish(retainSettled, budget, retainQCallError(errRetainIdentity))
		}
	}
	disposition, construction := held.perform(retainConstruction, budget, true, func() retainActionResult {
		if err := validateRetainInput(held, budget); err != nil {
			return retainActionResult{err: err}
		}
		if err := held.validateQNamespace(expected.qSlotLimits(), budget); err != nil {
			return retainActionResult{err: err}
		}
		if call.source.phase == "after_begin" {
			if _, err := retainPlacementValue(held, 5, budget); err != nil {
				return retainActionResult{err: err}
			}
			if err := held.releaseReady(budget); err != nil {
				return retainActionResult{err: err}
			}
			if err := held.relayWork(5, budget); err != nil {
				return retainActionResult{err: err}
			}
		}
		return retainActionResult{}
	})
	if disposition != retainSettled || construction.err != nil {
		return held.finish(disposition, budget, construction.err)
	}
	data, disposition, err := held.readInput(expected.qSlotLimit(retainQWriteSlot(args[4])), budget)
	if disposition != retainSettled {
		return held.finish(disposition, budget, err)
	}
	disposition, written := held.perform(retainObservation, budget, true, func() retainActionResult {
		failure := err
		if failure == nil {
			failure = held.writeQSlot(args[4], data, budget)
		}
		return retainActionResult{err: errors.Join(failure, held.recordQFailure(failure, environ, budget))}
	})
	return held.finish(disposition, budget, written.err)
}

func (h *retainHeldInput) begin(phase retainActionPhase, budget *retainBudget, clipped bool, work func() retainActionResult) error {
	if h.frozen.Load() {
		return retainLeaf("BD-AUTHORITY:prepare:budget:check:original_lifetime:status", errRetainDeadline)
	}
	if budget == nil || h.budget != nil && h.budget != budget {
		h.freeze()
		return retainLeaf("BD-AUTHORITY:prepare:budget:validate:helper_pair:shape", errRetainIdentity)
	}
	if h.budget == nil {
		h.budget = budget
	}
	if _, err := budget.remaining(clipped); err != nil {
		h.freeze()
		return err
	}
	operation := &h.actions[phase]
	if operation.started {
		return errRetainIdentity
	}
	operation.started, operation.pending = true, true
	operation.done = make(chan retainActionResult, 1)
	go func() { operation.done <- work() }()
	return nil
}

func (h *retainHeldInput) receive(phase retainActionPhase) bool {
	operation := &h.actions[phase]
	if !operation.pending {
		return operation.started
	}
	select {
	case operation.result = <-operation.done:
		operation.pending = false
		return true
	default:
		return false
	}
}

func (h *retainHeldInput) freeze() {
	h.frozen.Store(true)
	for phase := range h.actions {
		h.receive(retainActionPhase(phase))
	}
}

func (h *retainHeldInput) disposition() retainActionDisposition {
	if h.frozen.Load() {
		return retainHeldUntilExit
	}
	for i := range h.actions {
		if h.actions[i].pending {
			return retainHeldUntilExit
		}
	}
	return retainSettled
}

func (h *retainHeldInput) await(phase retainActionPhase, budget *retainBudget, clipped bool) (retainActionDisposition, retainActionResult) {
	operation := &h.actions[phase]
	if !operation.started {
		return retainHeldUntilExit, retainActionResult{err: errRetainIdentity}
	}
	h.receive(phase)
	left, err := budget.remaining(clipped)
	if err != nil {
		h.freeze()
		return retainHeldUntilExit, retainActionResult{err: errors.Join(operation.result.err, err)}
	}
	timer := time.NewTimer(left)
	defer timer.Stop()
	if operation.pending {
		select {
		case operation.result = <-operation.done:
			operation.pending = false
		case <-timer.C:
			h.freeze()
			return retainHeldUntilExit, retainActionResult{err: retainLeaf(
				"BD-AUTHORITY:prepare:budget:check:original_lifetime:status", errRetainDeadline)}
		}
	}
	if _, err := budget.remaining(clipped); err != nil {
		h.freeze()
		return retainHeldUntilExit, retainActionResult{err: errors.Join(operation.result.err, err)}
	}
	return retainSettled, operation.result
}

func (h *retainHeldInput) perform(phase retainActionPhase, budget *retainBudget, clipped bool,
	work func() retainActionResult) (retainActionDisposition, retainActionResult) {
	if err := h.begin(phase, budget, clipped, work); err != nil {
		return retainHeldUntilExit, retainActionResult{err: err}
	}
	return h.await(phase, budget, clipped)
}

func (h *retainHeldInput) clipped() bool {
	if h.qPipeline {
		return false
	}
	start := &h.actions[retainStart]
	return !start.started || start.pending || start.result.err != nil || start.result.status <= 0
}

func (h *retainHeldInput) release(budget *retainBudget) (retainActionDisposition, error) {
	if h.disposition() != retainSettled {
		return retainHeldUntilExit, errRetainIdentity
	}
	if _, err := budget.remaining(h.clipped()); err != nil {
		h.freeze()
		return retainHeldUntilExit, err
	}
	if h.actions[retainRelease].started {
		return retainSettled, h.actions[retainRelease].result.err
	}
	owned := h.checker != nil || h.work != nil || h.parent != nil || h.workRelay != nil
	owned = owned || h.store != nil && h.store.f != nil || h.storeFile != nil
	for _, file := range h.files {
		owned = owned || file != nil
	}
	for _, pipe := range h.pipes {
		owned = owned || pipe != nil
	}
	for _, file := range h.q {
		owned = owned || file != nil
	}
	owned = owned || h.qWriter != nil
	for _, file := range h.qWriters {
		owned = owned || file != nil
	}
	if !owned {
		h.actions[retainRelease].started = true
		return retainSettled, nil
	}
	disposition, result := h.perform(retainRelease, budget, h.clipped(), func() retainActionResult {
		return retainActionResult{err: h.close(budget)}
	})
	return disposition, result.err
}

func (h *retainHeldInput) finish(disposition retainActionDisposition, budget *retainBudget, result error) int {
	if budget == nil {
		if disposition != retainSettled || h.disposition() != retainSettled {
			os.Exit(1)
			runtime.KeepAlive(h)
		}
		return 1
	}
	if disposition == retainSettled && h.disposition() == retainSettled {
		if !h.actions[retainRelease].started {
			var err error
			disposition, err = h.release(budget)
			result = errors.Join(result, err)
		}
	} else {
		disposition = retainHeldUntilExit
	}
	if result != nil && !h.frozen.Load() && !h.actions[retainReporting].started {
		if _, err := budget.remaining(h.clipped()); err == nil {
			failure := result
			reportDisposition, report := h.perform(retainReporting, budget, h.clipped(), func() retainActionResult {
				return retainActionResult{err: reportRetainFailure(retainAdmittedWriter{h, budget, h.stderr}, failure)}
			})
			result = errors.Join(result, report.err)
			if reportDisposition != retainSettled {
				disposition = retainHeldUntilExit
			}
		}
	}
	if _, err := budget.remaining(h.clipped()); err != nil {
		h.freeze()
		result = errors.Join(result, err)
		disposition = retainHeldUntilExit
	}
	if disposition != retainSettled || h.disposition() != retainSettled {
		os.Exit(1)
		runtime.KeepAlive(h)
		return 1
	}
	if result != nil {
		return 1
	}
	return exitOK
}

func retainOpenDeclared(path string, directory bool, resource string, ops retainOps) (result *os.File, resultErr error) {
	closeID := "BD-AUTHORITY:prepare:" + resource + ":close:construction_handles:status"
	root, err := os.OpenRoot("/")
	if err != nil {
		return nil, err
	}
	defer func() {
		var err error
		if ops.closeRoot != nil {
			err = ops.closeRoot(root)
		} else {
			err = root.Close()
		}
		resultErr = errors.Join(resultErr, retainLeaf(closeID, err))
	}()
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	parent := os.NewFile(uintptr(fd), "/")
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	// Root follows confined links, so maintained exclusion also covers this explicit no-follow walk.
	if path != "/" {
		for i, part := range parts {
			flags := syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC | syscall.O_NONBLOCK
			if i < len(parts)-1 || directory {
				flags |= syscall.O_DIRECTORY
			}
			fd, openErr := syscall.Openat(int(parent.Fd()), part, flags, 0)
			closeErr := retainLeaf(closeID, ops.release(parent))
			if openErr != nil {
				return nil, errors.Join(openErr, closeErr)
			}
			parent = os.NewFile(uintptr(fd), part)
			if closeErr != nil {
				return nil, errors.Join(closeErr, retainLeaf(closeID, ops.release(parent)))
			}
		}
	}
	name := strings.TrimPrefix(path, "/")
	if name == "" {
		name = "."
	}
	flags := syscall.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC | syscall.O_NONBLOCK
	if directory {
		flags |= syscall.O_DIRECTORY
	}
	f, openErr := root.OpenFile(name, flags, 0)
	return f, errors.Join(openErr, retainLeaf(closeID, ops.release(parent)))
}

func retainReadHeld(fd int, cap int64, mode os.FileMode, digest, resource string, ops retainOps) ([]byte, error) {
	fail := func(emitter, predicate, check string, err error) ([]byte, error) {
		if resource == "runner" {
			id := "BD-AUTHORITY:prepare:launch:validate:expected:identity"
			switch emitter {
			case "fstat":
				id = "BD-AUTHORITY:prepare:launch:fstat:descriptor:read"
			case "pread":
				id = "BD-AUTHORITY:prepare:runner:pread:bytes:read"
			case "validate":
				id = "BD-AUTHORITY:prepare:launch:validate:owner:identity"
			case "decode":
				id = "BD-AUTHORITY:prepare:launch:decode:metadata:shape"
			}
			return nil, retainLeaf(id, err)
		}
		return nil, retainLeaf("BD-DOMAIN:prepare:"+resource+":"+emitter+":"+predicate+":"+check, err)
	}
	stat, pread := ops.fstat, ops.pread
	if stat == nil {
		stat = syscall.Fstat
	}
	if pread == nil {
		pread = syscall.Pread
	}
	var before syscall.Stat_t
	if err := stat(fd, &before); err != nil {
		return fail("fstat", "descriptor", "read", err)
	}
	if before.Mode&syscall.S_IFMT != syscall.S_IFREG || before.Mode&0777 != uint32(mode.Perm()) ||
		before.Nlink != 1 || int(before.Uid) != os.Geteuid() || before.Size <= 0 {
		return fail("validate", "metadata", "identity", errRetainIdentity)
	}
	if before.Size > cap {
		return fail("decode", "byte_cap", "bounds", errRetainCap)
	}
	hash := sha256.New()
	var buf [4096]byte
	var body []byte
	if resource == "manifest" {
		body = make([]byte, 0, int(before.Size))
	}
	var offset int64
	for offset < before.Size {
		size := min(int64(len(buf)), before.Size-offset)
		n, err := pread(fd, buf[:size], offset)
		if err != nil || n == 0 {
			if err == nil {
				err = io.ErrNoProgress
			}
			return fail("pread", "bytes", "read", err)
		}
		hash.Write(buf[:n])
		if resource == "manifest" {
			body = append(body, buf[:n]...)
		}
		offset += int64(n)
	}
	var after syscall.Stat_t
	if err := stat(fd, &after); err != nil {
		return fail("fstat", "descriptor", "read", err)
	}
	after.Atim = before.Atim
	if after != before || fmt.Sprintf("%x", hash.Sum(nil)) != digest {
		return fail("hash", "bytes", "identity", errRetainIdentity)
	}
	return body, nil
}

func retainObjectNames() [13]string {
	return [13]string{"manifest", "p", "h", "q", "r", "w1", "w2", "w3", "w4", "w5", "w6", "w7", "runner"}
}

func (h *retainHeldInput) close(budget *retainBudget) error {
	for phase := range h.actions {
		if retainActionPhase(phase) != retainRelease && h.actions[phase].pending {
			return retainLeaf("BD-AUTHORITY:execution:runner:observe:invocation_closure:status", errRetainIdentity)
		}
	}
	var failures []error
	if h.storeFile != nil {
		if err := h.store.closeFile(h.storeFile, h.storeFileName, h.storeFileRole); err != nil {
			failures = append(failures, err)
		}
	}
	if h.store != nil {
		failures = append(failures, h.store.close())
	}
	for _, pipe := range h.pipes {
		if pipe == nil {
			continue
		}
		for _, end := range [2]*retainPipeEnd{&pipe.read, &pipe.write} {
			if end.file != nil {
				if err := h.releaseReady(budget); err != nil {
					return errors.Join(errors.Join(failures...), err)
				}
				failures = append(failures, end.close())
			}
		}
	}
	failures = append(failures, h.closeQ(budget))
	if h.workRelay != nil {
		if err := h.releaseReady(budget); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		failures = append(failures, retainLeaf("BD-AUTHORITY:execution:work:close:relay_copy:status", h.ops.release(h.workRelay)))
		h.workRelay = nil
	}
	if h.work != nil {
		if err := h.releaseReady(budget); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		failures = append(failures, retainInventoryFailure("close", "root_handle", "status", h.ops.release(h.work)))
		h.work = nil
	}
	if h.parent != nil {
		if err := h.releaseReady(budget); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		failures = append(failures, retainInventoryFailure("close", "parent_handle", "status", h.ops.release(h.parent)))
		h.parent = nil
	}
	names := retainObjectNames()
	for i, f := range h.files {
		if f == nil {
			continue
		}
		if err := h.releaseReady(budget); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		if err := h.ops.release(f); err != nil {
			failures = append(failures, retainLeaf("BD-AUTHORITY:prepare:"+names[i]+":close:held_object:status", err))
		}
		h.files[i] = nil
	}
	if h.checker != nil {
		if err := h.releaseReady(budget); err != nil {
			return errors.Join(errors.Join(failures...), err)
		}
		if err := h.ops.release(h.checker); err != nil {
			failures = append(failures, retainLeaf("BD-AUTHORITY:prepare:checker:close:qualified_copy:status", err))
		}
		h.checker = nil
	}
	return errors.Join(failures...)
}

func (h *retainHeldInput) releaseReady(budget *retainBudget) error {
	if budget == nil || h.budget != nil && h.budget != budget {
		h.frozen.Store(true)
		return retainLeaf("BD-AUTHORITY:prepare:budget:validate:helper_pair:shape", errRetainIdentity)
	}
	if h.frozen.Load() {
		return retainLeaf("BD-AUTHORITY:prepare:budget:check:original_lifetime:status", errRetainDeadline)
	}
	_, err := budget.remaining(h.clipped())
	if err != nil {
		h.frozen.Store(true)
	}
	return err
}

func retainDevice(dev uint64) (uint64, uint64) {
	return (dev>>8)&0xfff | (dev>>32)&0xfffff000, dev&0xff | (dev>>12)&0xffffff00
}

func retainHostRoot(binding retainHostBinding, ops retainOps) error {
	stat := ops.stat
	if stat == nil {
		stat = syscall.Stat
	}
	var actual syscall.Stat_t
	if err := stat("/", &actual); err != nil {
		return retainLeaf("BD-DOMAIN:prepare:host_root:stat:metadata:read", err)
	}
	if binding.Root[0] != strconv.FormatUint(uint64(actual.Dev), 10) ||
		binding.Root[1] != strconv.FormatUint(actual.Ino, 10) {
		return retainLeaf("BD-DOMAIN:prepare:profile:manifest:epoch:identity", errRetainIdentity)
	}
	return nil
}

func retainHostObservations(binding retainHostBinding, ops retainOps) (result error) {
	if err := retainHostRoot(binding, ops); err != nil {
		return err
	}
	boot, err := retainSourceRead("/proc/sys/kernel/random/boot_id", "boot_id", ops)
	if err != nil {
		return err
	}
	if len(boot) != 37 || boot[36] != '\n' {
		return retainLeaf("BD-DOMAIN:prepare:boot_id:decode:source:shape", errRetainIdentity)
	}
	for i, c := range boot[:36] {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c == '-' {
				continue
			}
		} else if c >= '0' && c <= '9' || c >= 'a' && c <= 'f' {
			continue
		}
		return retainLeaf("BD-DOMAIN:prepare:boot_id:decode:source:shape", errRetainIdentity)
	}
	if string(boot[:36]) != binding.Boot {
		return retainLeaf("BD-DOMAIN:prepare:profile:manifest:epoch:identity", errRetainIdentity)
	}
	readlink := ops.readlink
	if readlink == nil {
		readlink = syscall.Readlink
	}
	var target [129]byte
	n, err := readlink("/proc/self/ns/mnt", target[:])
	if err != nil {
		return retainLeaf("BD-DOMAIN:prepare:host_ns:readlink:target:read", err)
	}
	if n < 7 || n > 128 || !bytes.HasPrefix(target[:n], []byte("mnt:[")) || target[n-1] != ']' {
		return retainLeaf("BD-DOMAIN:prepare:host_ns:decode:target:shape", errRetainIdentity)
	}
	namespace := string(target[5 : n-1])
	if _, err := retainUnsigned(namespace); err != nil || namespace == "0" {
		return retainLeaf("BD-DOMAIN:prepare:host_ns:decode:target:shape", errRetainIdentity)
	}
	open := ops.open
	if open == nil {
		open = os.OpenFile
	}
	file, err := open("/proc/self/ns/mnt", os.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return retainLeaf("BD-DOMAIN:prepare:host_ns:open:descriptor:read", err)
	}
	defer func() {
		result = errors.Join(result, retainLeaf("BD-DOMAIN:prepare:host_ns:close:held_descriptor:status", ops.release(file)))
	}()
	fd, err := retainFileFD(file)
	if err != nil {
		return retainLeaf("BD-DOMAIN:prepare:host_ns:fstat:descriptor:read", err)
	}
	stat := ops.fstat
	if stat == nil {
		stat = syscall.Fstat
	}
	var actual syscall.Stat_t
	if err := stat(fd, &actual); err != nil {
		return retainLeaf("BD-DOMAIN:prepare:host_ns:fstat:descriptor:read", err)
	}
	if namespace != binding.Mntns || strconv.FormatUint(actual.Ino, 10) != binding.Mntns {
		return retainLeaf("BD-DOMAIN:prepare:profile:manifest:epoch:identity", errRetainIdentity)
	}
	return nil
}

func retainMountID(f *os.File, unique bool) (uint64, error) {
	fd, err := retainFileFD(f)
	if err != nil {
		return 0, err
	}
	return retainMountIDFD(fd, unique)
}

func retainMountIDFD(fd int, unique bool) (uint64, error) {
	var raw [256]byte
	name := [1]byte{}
	mask := uintptr(0x1000)
	if unique {
		mask = 0x4000
	}
	if runtime.GOARCH != "amd64" {
		return 0, syscall.ENOSYS
	}
	_, _, errno := syscall.Syscall6(332, uintptr(fd), uintptr(unsafe.Pointer(&name[0])), 0x1000,
		mask, uintptr(unsafe.Pointer(&raw[0])), 0)
	if errno != 0 {
		return 0, errno
	}
	if *(*uint32)(unsafe.Pointer(&raw[0]))&uint32(mask) == 0 {
		return 0, errRetainIdentity
	}
	return *(*uint64)(unsafe.Pointer(&raw[144])), nil
}

type retainDirectoryReader struct {
	fd     int
	dirent func(int, []byte) (int, error)
}

func (reader retainDirectoryReader) Read(data []byte) (int, error) {
	n, err := reader.dirent(reader.fd, data)
	if n == 0 && err == nil {
		err = io.EOF
	}
	return n, err
}

func retainReadDirectorySource(file *os.File, cap int64, ops retainOps) ([]byte, error) {
	raw, err := file.SyscallConn()
	if err != nil {
		return nil, err
	}
	read := ops.dirent
	if read == nil {
		read = syscall.ReadDirent
	}
	var data []byte
	var readErr error
	err = raw.Control(func(fd uintptr) {
		data, readErr = retainReadBounded(retainDirectoryReader{int(fd), read}, cap)
	})
	return data, errors.Join(readErr, err)
}

func retainSourceRead(path, source string, ops retainOps) ([]byte, error) {
	stage := "prepare"
	switch source {
	case "init_stat", "init_status", "pidfd_info", "init_limits":
		stage = "execution"
	case "mountinfo", "boot_id", "sys_dev", "sys_partition", "sys_start", "sys_size",
		"sys_parent_size", "sys_diskseq", "sys_namespace", "sys_model", "sys_serial",
		"sys_firmware", "sys_transport", "sys_pci", "sys_holders", "sys_slaves":
	default:
		panic("invalid retention observation source")
	}
	fail := func(emitter, check string, err error) error {
		return retainLeaf("BD-DOMAIN:"+stage+":"+source+":"+emitter+":source:"+check, err)
	}
	cap := int64(65536)
	if source == "mountinfo" {
		cap = 1048576
	}
	directory := source == "sys_holders" || source == "sys_slaves"
	flags := os.O_RDONLY | syscall.O_CLOEXEC | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if directory {
		flags |= syscall.O_DIRECTORY
	}
	open := ops.open
	if open == nil {
		open = os.OpenFile
	}
	if ops.physicalOpen != nil {
		switch source {
		case "mountinfo", "sys_dev", "sys_partition", "sys_start", "sys_size", "sys_parent_size",
			"sys_diskseq", "sys_namespace", "sys_model", "sys_serial", "sys_firmware",
			"sys_transport", "sys_pci", "sys_holders", "sys_slaves":
			open = ops.physicalOpen
		}
	}
	file, err := open(path, flags, 0)
	if err != nil {
		return nil, fail("open", "read", err)
	}
	var data []byte
	var readErr error
	if directory {
		data, readErr = retainReadDirectorySource(file, cap, ops)
	} else {
		data, readErr = retainReadFile(file, cap, ops)
	}
	if readErr != nil {
		readErr = fail("read", "read", readErr)
	} else if int64(len(data)) > cap {
		readErr = fail("decode", "shape", errRetainCap)
	}
	closeErr := ops.release(file)
	if closeErr != nil {
		closeErr = fail("close", "status", closeErr)
	}
	if err := errors.Join(readErr, closeErr); err != nil {
		return nil, err
	}
	return data, nil
}

func retainDomainMountID(fd int, unique bool, observe func(int, bool) (uint64, error)) (uint64, error) {
	if observe == nil {
		observe = retainMountIDFD
	}
	id, err := observe(fd, unique)
	if err == nil && id == 0 {
		err = errRetainIdentity
	}
	if err != nil {
		kind, check := "ordinary", "read"
		if unique {
			kind = "unique"
		}
		if errors.Is(err, errRetainIdentity) {
			check = "shape"
		}
		return 0, retainLeaf("BD-DOMAIN:prepare:domain:statx:"+kind+":"+check, err)
	}
	return id, nil
}

func retainStatDomain(fd int, d retainDomain, ops retainOps) error {
	fail := func(emitter, predicate, check string, err error) error {
		return retainLeaf("BD-DOMAIN:prepare:domain:"+emitter+":"+predicate+":"+check, err)
	}
	stat, statfs, mountID := ops.fstat, ops.fstatfs, ops.mountID
	if ops.physicalStatfs != nil {
		statfs = ops.physicalStatfs
	}
	if ops.physicalMountID != nil {
		mountID = ops.physicalMountID
	}
	if stat == nil {
		stat = syscall.Fstat
	}
	if statfs == nil {
		statfs = syscall.Fstatfs
	}
	if mountID == nil {
		mountID = retainMountIDFD
	}
	var st syscall.Stat_t
	if err := stat(fd, &st); err != nil {
		return fail("fstat", "root", "read", err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
		return fail("root", "directory", "shape", errRetainIdentity)
	}
	device := uint64(st.Dev)
	if ops.physicalDevice != nil {
		var err error
		device, err = ops.physicalDevice(fd, device)
		if err != nil {
			return fail("fstat", "root", "read", err)
		}
	}
	major, minor := retainDevice(device)
	want := []string{fmt.Sprint(major), fmt.Sprint(minor), fmt.Sprint(st.Ino)}
	for i, value := range want {
		if value != d.root[i] {
			return fail("root", "object", "identity", errRetainIdentity)
		}
	}
	if fmt.Sprint(st.Uid) != d.root[5] || int(st.Uid) != os.Geteuid() || st.Mode&07777 != 0700 {
		return fail("root", "owner", "identity", errRetainIdentity)
	}
	for i, unique := range []bool{false, true} {
		id, err := retainDomainMountID(fd, unique, mountID)
		if err != nil {
			return err
		}
		if fmt.Sprint(id) != d.root[i+3] {
			return fail("root", "mount", "identity", errRetainIdentity)
		}
	}
	var fs syscall.Statfs_t
	if err := statfs(fd, &fs); err != nil {
		return fail("fstatfs", "root", "read", err)
	}
	if fs.Type != 0xef53 || fs.Bsize <= 0 || fs.Bavail > fs.Blocks || fs.Ffree > fs.Files {
		return fail("fstatfs", "root", "shape", errRetainIdentity)
	}
	if fmt.Sprint(fs.Bsize) != d.fs[4] || fmt.Sprint(fs.Blocks) != d.fs[5] || fmt.Sprint(fs.Files) != d.fs[6] ||
		fmt.Sprint(uint32(fs.Fsid.X__val[0])) != d.fs[8] || fmt.Sprint(uint32(fs.Fsid.X__val[1])) != d.fs[9] {
		return fail("geometry", "features", "identity", errRetainIdentity)
	}
	usableBytes, _ := retainUnsigned(d.occupancy[2])
	usableInodes, _ := retainUnsigned(d.occupancy[3])
	if fs.Bavail > ^uint64(0)/uint64(fs.Bsize) || fs.Bavail*uint64(fs.Bsize) < usableBytes {
		return fail("admit", "bytes", "bounds", errRetainCap)
	}
	if fs.Ffree < usableInodes {
		return fail("admit", "inodes", "bounds", errRetainCap)
	}
	return nil
}

func retainFileFD(f *os.File) (fd int, err error) {
	fd = -1
	raw, err := f.SyscallConn()
	if err != nil {
		return fd, err
	}
	err = raw.Control(func(value uintptr) { fd = int(value) })
	return fd, err
}

func (h *retainHeldInput) descriptor(index int) (int, error) {
	if h.borrowed {
		switch index {
		case 0:
			return 3, nil
		case 12:
			return 18, nil
		default:
			return index + 5, nil
		}
	}
	if h.files[index] == nil {
		return -1, os.ErrInvalid
	}
	return retainFileFD(h.files[index])
}

func retainFcntl(fd uintptr, command, argument int, ops retainOps) (uintptr, error) {
	if ops.fcntl != nil {
		return ops.fcntl(fd, command, argument)
	}
	result, _, errno := syscall.Syscall(syscall.SYS_FCNTL, fd, uintptr(command), uintptr(argument))
	if errno != 0 {
		return result, errno
	}
	return result, nil
}

type retainPipeEnd struct {
	file    *os.File
	closeFn func(*os.File) error
	closeID string
}

func (end *retainPipeEnd) close() error {
	file := end.file
	end.file = nil
	if file == nil {
		return nil
	}
	close := end.closeFn
	if close == nil {
		close = (*os.File).Close
	}
	return retainLeaf(end.closeID, close(file))
}

type retainPipe struct {
	read, write retainPipeEnd
}

func (pipe *retainPipe) close() error {
	if pipe == nil {
		return nil
	}
	return errors.Join(pipe.read.close(), pipe.write.close())
}

func retainPipeDeadline(file *os.File, role, direction string, deadline time.Time, ops retainOps) error {
	var err error
	switch direction {
	case "read":
		if ops.readDeadline == nil {
			err = file.SetReadDeadline(deadline)
		} else {
			err = ops.readDeadline(file, deadline)
		}
	case "write":
		if ops.writeDeadline == nil {
			err = file.SetWriteDeadline(deadline)
		} else {
			err = ops.writeDeadline(file, deadline)
		}
	default:
		panic("invalid retention deadline direction")
	}
	if err != nil {
		return retainLeaf("BD-AUTHORITY:prepare:"+role+":configure:"+direction+"_deadline:status", err)
	}
	return nil
}

func retainSizePipe(file *os.File, role string, ops retainOps) error {
	prefix := "BD-DOMAIN:execution:"
	switch role {
	case "token_lane", "framer_transport":
		prefix = "BD-QCONTROL:diagnostic:"
	case "gate_release", "gate_attached", "gate_config", "exec_error":
	default:
		panic("invalid bounded retention pipe")
	}
	fail := func(suffix string, err error) error { return retainLeaf(prefix+role+suffix, err) }
	raw, err := file.SyscallConn()
	if err != nil {
		return fail(":fcntl:set_capacity:status", err)
	}
	var result error
	err = raw.Control(func(fd uintptr) {
		set, err := retainFcntl(fd, 1031, 4096, ops)
		if err != nil {
			result = fail(":fcntl:set_capacity:status", err)
			return
		}
		get, err := retainFcntl(fd, 1032, 0, ops)
		if err != nil {
			result = fail(":fcntl:get_capacity:read", err)
			return
		}
		if set == 0 || set > 4096 || get == 0 || get > 4096 || set != get {
			result = fail(":validate:effective_capacity:bounds", errRetainCap)
		}
	})
	if err != nil {
		result = errors.Join(result, fail(":fcntl:set_capacity:status", err))
	}
	return result
}

func retainNewPipe(role string, deadline time.Time, ops retainOps) (*retainPipe, error) {
	var allocationID, readID, writeID string
	var bounded, readDeadline, writeDeadline bool
	switch role {
	case "internal_launch":
		allocationID = "BD-AUTHORITY:prepare:launch:pipe:original_channel:status"
		readID, writeID = "BD-AUTHORITY:prepare:launch:close:original_reader:status", "BD-AUTHORITY:prepare:launch:close:original_writer:status"
		readDeadline, writeDeadline = true, true
	case "child_stdin":
		allocationID = "BD-AUTHORITY:prepare:launch:pipe:stdin_channel:status"
		readID, writeID = "BD-AUTHORITY:prepare:launch:close:child_reader:status", "BD-AUTHORITY:prepare:launch:close:child_stdin:status"
		writeDeadline = true
	case "custody":
		allocationID = "BD-AUTHORITY:retention:custody:pipe:original_channel:status"
		readID, writeID = "BD-AUTHORITY:retention:custody:close:capture_reader:status", "BD-AUTHORITY:retention:custody:close:parent_writer:status"
		readDeadline = true
	case "runner_diagnostic":
		allocationID = "BD-AUTHORITY:prepare:runner:pipe:diagnostic_channel:status"
		readID, writeID = "BD-AUTHORITY:prepare:runner:close:diagnostic_reader:status", "BD-AUTHORITY:prepare:runner:close:diagnostic_writer:status"
		readDeadline = true
	case "token_lane":
		allocationID = "BD-QCONTROL:diagnostic:token_lane:pipe:owned_channel:status"
		readID, writeID = "BD-QCONTROL:diagnostic:token_lane:close:read_end:status", "BD-QCONTROL:diagnostic:token_lane:close:write_end:status"
		bounded, readDeadline, writeDeadline = true, true, true
	case "framer_transport":
		allocationID = "BD-QCONTROL:diagnostic:framer_transport:pipe:owned_channel:status"
		readID, writeID = "BD-QCONTROL:diagnostic:framer_transport:close:read_end:status", "BD-QCONTROL:diagnostic:framer_transport:close:write_end:status"
		bounded, readDeadline, writeDeadline = true, true, true
	case "gate_release":
		allocationID = "BD-DOMAIN:execution:gate_release:pipe:owned_channel:status"
		readID, writeID = "BD-DOMAIN:execution:gate_release:close:parent_reader:status", "BD-DOMAIN:execution:gate_release:close:write_end:status"
		bounded, writeDeadline = true, true
	case "gate_attached":
		allocationID = "BD-DOMAIN:execution:gate_attached:pipe:owned_channel:status"
		readID, writeID = "BD-DOMAIN:execution:gate_attached:close:read_end:status", "BD-DOMAIN:execution:gate_attached:close:parent_writer:status"
		bounded, readDeadline = true, true
	case "gate_config":
		allocationID = "BD-DOMAIN:execution:gate_config:pipe:owned_channel:status"
		readID, writeID = "BD-DOMAIN:execution:gate_config:close:read_end:status", "BD-DOMAIN:execution:gate_config:close:parent_writer:status"
		bounded, readDeadline = true, true
	default:
		panic("invalid retention pipe role")
	}
	create := ops.pipe
	if create == nil {
		create = os.Pipe
	}
	reader, writer, err := create()
	if err != nil {
		return nil, retainLeaf(allocationID, err)
	}
	pipe := &retainPipe{retainPipeEnd{reader, ops.close, readID}, retainPipeEnd{writer, ops.close, writeID}}
	fail := func(err error) (*retainPipe, error) { return nil, errors.Join(err, pipe.close()) }
	if bounded {
		if err := retainSizePipe(reader, role, ops); err != nil {
			return fail(err)
		}
	}
	if readDeadline {
		if err := retainPipeDeadline(reader, role, "read", deadline, ops); err != nil {
			return fail(err)
		}
	}
	if writeDeadline {
		if err := retainPipeDeadline(writer, role, "write", deadline, ops); err != nil {
			return fail(err)
		}
	}
	return pipe, nil
}

func retainCheckerCopy(ops retainOps) (*os.File, error) {
	fd, err := retainFcntl(4, syscall.F_DUPFD_CLOEXEC, 0, ops)
	if err != nil {
		return nil, retainLeaf("BD-AUTHORITY:prepare:checker:dup:qualified_copy:status", err)
	}
	return os.NewFile(fd, "checker"), nil
}

func validateRetainInput(h *retainHeldInput, budget *retainBudget) error {
	checkerFD := 4
	var err error
	if !h.borrowed {
		checkerFD, err = retainFileFD(h.checker)
		if err != nil {
			return retainLeaf("BD-DOMAIN:prepare:checker:fstat:descriptor:read", err)
		}
	}
	if _, err := retainReadHeld(checkerFD, 33554432, 0500, h.owner.launch.checker, "checker", h.ops); err != nil {
		return err
	}
	manifestFD, err := h.descriptor(0)
	if err != nil {
		return retainLeaf("BD-DOMAIN:prepare:manifest:fstat:descriptor:read", err)
	}
	data, err := retainReadHeld(manifestFD, 65536, 0600, h.owner.launch.manifest, "manifest", h.ops)
	if err != nil {
		return err
	}
	h.manifest, h.domains, err = decodeRetainManifest(data, h.owner.launch)
	if err != nil {
		return err
	}
	if _, err := budget.remaining(true); err != nil {
		return err
	}
	if err := retainHostObservations(h.manifest.HostBinding, h.ops); err != nil {
		return err
	}
	runnerFD, err := h.descriptor(12)
	if err != nil {
		return retainLeaf("BD-AUTHORITY:prepare:launch:fstat:descriptor:read", err)
	}
	stat := h.ops.fstat
	if stat == nil {
		stat = syscall.Fstat
	}
	var runner syscall.Stat_t
	if err := stat(runnerFD, &runner); err != nil {
		return retainLeaf("BD-AUTHORITY:prepare:launch:fstat:descriptor:read", err)
	}
	if runner.Mode&syscall.S_IFMT != syscall.S_IFREG || runner.Mode&0022 != 0 {
		return retainLeaf("BD-AUTHORITY:prepare:launch:validate:owner:identity", errRetainIdentity)
	}
	if _, err := retainReadHeld(runnerFD, 1048576, os.FileMode(runner.Mode&0777), h.owner.launch.runner, "runner", h.ops); err != nil {
		return err
	}
	for i, domain := range h.domains {
		if _, err := budget.remaining(true); err != nil {
			return err
		}
		fd, err := h.descriptor(i + 1)
		if err != nil {
			return retainLeaf("BD-DOMAIN:prepare:domain:fstat:root:read", err)
		}
		if err := retainStatDomain(fd, domain, h.ops); err != nil {
			return err
		}
	}
	return nil
}

func constructRetainInput(h *retainHeldInput, budget *retainBudget) (retainActionDisposition, error) {
	disposition, result := h.perform(retainConstruction, budget, true, func() retainActionResult {
		var err error
		h.checker, err = retainCheckerCopy(h.ops)
		if err != nil {
			return retainActionResult{err: err}
		}
		names := retainObjectNames()
		o := h.owner
		paths := [13]string{o.manifest, o.roots[0], o.roots[1], o.roots[2], o.roots[3], o.roots[4],
			o.roots[5], o.roots[6], o.roots[7], o.roots[8], o.roots[9], o.roots[10], o.runner}
		for i, path := range paths {
			if _, err := budget.remaining(true); err != nil {
				return retainActionResult{err: err}
			}
			f, err := retainOpenDeclared(path, i > 0 && i < 12, names[i], h.ops)
			h.files[i] = f
			if err != nil {
				return retainActionResult{err: retainLeaf(
					"BD-AUTHORITY:prepare:"+names[i]+":open:declared_object:status", err)}
			}
		}
		return retainActionResult{err: validateRetainInput(h, budget)}
	})
	return disposition, result.err
}

var retainContextKeys = []string{"run", "attempt", "image", "inputs", "protocol", "fixture", "build"}

func retainContext(raw string, l retainLaunch) (retainIdentity, error) {
	var identity retainIdentity
	if len(raw) == 0 || len(raw) > 1024 {
		return identity, errRetainCap
	}
	fields, err := decodeStrictObject([]byte(raw), retainContextKeys)
	if err != nil || json.Unmarshal([]byte(raw), &identity) != nil {
		return identity, errRetainIdentity
	}
	identity.Schema = 1
	if identity.valid() != nil || identity.Run != l.run || identity.Attempt != l.attempt {
		return identity, errRetainIdentity
	}
	var canonical bytes.Buffer
	canonical.WriteByte('{')
	for i, key := range retainContextKeys {
		if i != 0 {
			canonical.WriteByte(',')
		}
		canonical.Write(encodeJSON(key))
		canonical.WriteByte(':')
		var value string
		if json.Unmarshal(fields[key], &value) != nil {
			return identity, errRetainIdentity
		}
		canonical.Write(encodeJSON(value))
	}
	canonical.WriteByte('}')
	if canonical.String() != raw {
		return identity, errRetainIdentity
	}
	return identity, nil
}
func retainCompareContext(launch retainLaunch, original, actual string) error {
	expected, err := parseRetainExpectedPublication(original)
	if err != nil {
		return err
	}
	if _, err := retainContext(actual, launch); err != nil {
		return retainLeaf("BD-AUTHORITY:prepare:context:validate:original_record:shape", err)
	}
	if expected.context != actual {
		return retainLeaf("BD-AUTHORITY:prepare:context:validate:actual_binding:identity", errRetainIdentity)
	}
	return nil
}

func retainEnvironmentPair(environ []string) (string, string, error) {
	var literal string
	count := 0
	for _, entry := range environ {
		if value, ok := strings.CutPrefix(entry, retainBudgetEnv+"="); ok {
			literal = value
			count++
		}
	}
	d, r, ok := strings.Cut(literal, ":")
	if count != 1 || len(literal) > 23 || !ok || strings.Contains(r, ":") {
		return "", "", retainLeaf("BD-AUTHORITY:prepare:budget:validate:runner_pair:shape", errRetainIdentity)
	}
	if _, err := retainDecimal(d); err != nil {
		return "", "", retainLeaf("BD-AUTHORITY:prepare:budget:validate:runner_pair:shape", err)
	}
	if _, err := retainDecimal(r); err != nil {
		return "", "", retainLeaf("BD-AUTHORITY:prepare:budget:validate:runner_pair:shape", err)
	}
	return d, r, nil
}

func retainOriginalPair(environ []string, d, r string) error {
	actualD, actualR, err := retainEnvironmentPair(environ)
	if err != nil {
		return err
	}
	if actualD != d || actualR != r {
		return retainLeaf("BD-AUTHORITY:prepare:budget:validate:original_pair:identity", errRetainIdentity)
	}
	return nil
}

type retainFileReader struct {
	file *os.File
	read func(*os.File, []byte) (int, error)
}

func (reader retainFileReader) Read(data []byte) (int, error) {
	return reader.read(reader.file, data)
}

type retainFileWriter struct {
	file  *os.File
	write func(*os.File, []byte) (int, error)
}

func (writer retainFileWriter) Write(data []byte) (int, error) {
	return writer.write(writer.file, data)
}

type retainAdmittedReader struct {
	owner  *retainHeldInput
	budget *retainBudget
	reader io.Reader
}

func (r retainAdmittedReader) Read(data []byte) (int, error) {
	if err := r.owner.releaseReady(r.budget); err != nil {
		return 0, err
	}
	return r.reader.Read(data)
}

func retainReadBounded(reader io.Reader, cap int64) ([]byte, error) {
	data := make([]byte, int(cap)+1)
	used := 0
	for used < len(data) {
		n, err := reader.Read(data[used:])
		used += n
		if err == io.EOF {
			return data[:used], nil
		}
		if err != nil {
			return data[:used], err
		}
		if n == 0 {
			return data[:used], io.ErrNoProgress
		}
	}
	return data, nil
}
func (h *retainHeldInput) readInput(cap int64, budget *retainBudget) ([]byte, retainActionDisposition, error) {
	if h.stdin == nil {
		h.stdin = os.Stdin
	}
	disposition, result := h.perform(retainStdin, budget, true, func() retainActionResult {
		data, err := retainReadBounded(retainAdmittedReader{h, budget, h.stdin}, cap)
		return retainActionResult{data: data, err: err}
	})
	return result.data, disposition, result.err
}

func retainReadFile(file *os.File, cap int64, ops retainOps) ([]byte, error) {
	if ops.read != nil {
		return retainReadBounded(retainFileReader{file, ops.read}, cap)
	}
	return retainReadBounded(file, cap)
}

func (h *retainHeldInput) readFile(file *os.File, cap int64, budget *retainBudget) ([]byte, error) {
	read := h.ops.read
	if read == nil {
		read = (*os.File).Read
	}
	return retainReadBounded(retainAdmittedReader{h, budget, retainFileReader{file, read}}, cap)
}

func (h *retainHeldInput) writeFile(file *os.File, data []byte, budget *retainBudget) error {
	write := h.ops.write
	if write == nil {
		write = (*os.File).Write
	}
	return retainCompleteWrite(retainAdmittedWriter{h, budget, retainFileWriter{file, write}}, data)
}

type retainAdmittedWriter struct {
	owner  *retainHeldInput
	budget *retainBudget
	writer io.Writer
}

func (w retainAdmittedWriter) Write(data []byte) (int, error) {
	if err := w.owner.releaseReady(w.budget); err != nil {
		return 0, err
	}
	return w.writer.Write(data)
}

func retainCompleteWrite(w io.Writer, data []byte) error {
	if len(data) == 0 {
		return nil
	}
	n, err := w.Write(data)
	if err != nil {
		return err
	}
	if n == 0 {
		return io.ErrNoProgress
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return nil
}

func retainCheckedOutput(h *retainHeldInput, budget *retainBudget, w io.Writer, data []byte, writeID, closeID string) error {
	werr := retainLeaf(writeID, retainCompleteWrite(retainAdmittedWriter{h, budget, w}, data))
	var cerr error
	if closer, ok := w.(io.Closer); ok {
		if err := h.releaseReady(budget); err != nil {
			return errors.Join(werr, err)
		}
		cerr = retainLeaf(closeID, closer.Close())
	}
	return errors.Join(werr, cerr)
}

func retainInternalLaunch(h *retainHeldInput, budget *retainBudget) (retainActionDisposition, error) {
	pipe := h.pipes[0]
	if err := h.begin(retainOriginalWrite, budget, true, func() retainActionResult {
		err := retainLeaf("BD-AUTHORITY:prepare:launch:write:original_record:write",
			h.writeFile(pipe.write.file, []byte(h.owner.launch.raw), budget))
		return retainActionResult{err: errors.Join(err, pipe.write.close())}
	}); err != nil {
		return retainHeldUntilExit, err
	}
	disposition, read := h.perform(retainOriginalRead, budget, true, func() retainActionResult {
		data, err := h.readFile(pipe.read.file, 4096, budget)
		if err != nil {
			err = retainLeaf("BD-AUTHORITY:prepare:launch:read:bounded_record:read", err)
		} else if len(data) > 4096 {
			err = retainLeaf("BD-AUTHORITY:prepare:launch:validate:canonical:shape", errRetainCap)
		} else if string(data) != h.owner.launch.raw {
			err = retainLeaf("BD-AUTHORITY:prepare:launch:validate:expected:identity", errRetainIdentity)
		}
		return retainActionResult{err: errors.Join(err, pipe.read.close())}
	})
	if disposition != retainSettled {
		h.receive(retainOriginalWrite)
		return disposition, errors.Join(read.err, h.actions[retainOriginalWrite].result.err)
	}
	disposition, written := h.await(retainOriginalWrite, budget, true)
	return disposition, errors.Join(read.err, written.err)
}

func retainFstatAt(fd int, path string, st *syscall.Stat_t, ops retainOps) error {
	if ops.fstatAt != nil {
		return ops.fstatAt(fd, path, st)
	}
	var name [4097]byte
	if runtime.GOARCH != "amd64" || path == "" || len(path) >= len(name) || strings.IndexByte(path, 0) >= 0 {
		return errRetainIdentity
	}
	copy(name[:], path)
	_, _, errno := syscall.Syscall6(syscall.SYS_NEWFSTATAT, uintptr(fd), uintptr(unsafe.Pointer(&name[0])),
		uintptr(unsafe.Pointer(st)), 0x100, 0, 0)
	runtime.KeepAlive(name)
	runtime.KeepAlive(st)
	if errno != 0 {
		return errno
	}
	return nil
}

func retainPlacementValue(held *retainHeldInput, workFD int, budget *retainBudget) ([]byte, error) {
	launch := held.owner.launch
	refuse := func(err error) ([]byte, error) {
		return nil, retainLeaf("BC-PLACEMENT:prepare:parent_root:validate:object:identity", err)
	}
	if launch.purpose != "acquire" || len(launch.role) != 2 || launch.role[0] != 'W' ||
		launch.role[1] < '1' || launch.role[1] > '7' {
		return refuse(errRetainIdentity)
	}
	index := int(launch.role[1] - '1')
	if len(held.domains) != 11 || len(held.manifest.Recipe.Slots) != 7 ||
		held.domains[index+4].role != launch.role || held.manifest.Recipe.Slots[index] != launch.slot {
		return refuse(errRetainIdentity)
	}
	domain := held.domains[index+4]
	domainFD, err := held.descriptor(index + 5)
	if err != nil {
		return nil, retainLeaf("BC-PLACEMENT:prepare:parent_root:fstat:metadata:read", err)
	}
	stat := held.ops.fstat
	if stat == nil {
		stat = syscall.Fstat
	}
	var root, work, parent, named, after syscall.Stat_t
	for _, item := range [...]struct {
		fd     int
		target *syscall.Stat_t
	}{
		{domainFD, &root}, {workFD, &work},
	} {
		if _, err := budget.remaining(true); err != nil {
			return nil, err
		}
		if err := stat(item.fd, item.target); err != nil {
			return nil, retainLeaf("BC-PLACEMENT:prepare:parent_root:fstat:metadata:read", err)
		}
	}
	if root.Mode&syscall.S_IFMT != syscall.S_IFDIR || root.Mode&07777 != 0700 ||
		int(root.Uid) != os.Geteuid() || strconv.FormatUint(root.Ino, 10) != domain.root[2] ||
		work.Mode&syscall.S_IFMT != syscall.S_IFDIR || work.Mode&07777 != 0700 ||
		int(work.Uid) != os.Geteuid() || int(work.Gid) != os.Getegid() || work.Nlink < 2 ||
		work.Ino == 0 || work.Ino == root.Ino || work.Dev != root.Dev {
		return refuse(errRetainIdentity)
	}
	workPath := launch.run + "/work"
	for _, item := range [...]struct {
		path   string
		target *syscall.Stat_t
	}{
		{launch.run, &parent}, {workPath, &named}, {launch.run, &after},
	} {
		if _, err := budget.remaining(true); err != nil {
			return nil, err
		}
		if err := retainFstatAt(domainFD, item.path, item.target, held.ops); err != nil {
			return nil, retainLeaf("BC-PLACEMENT:prepare:parent_root:fstat:metadata:read", err)
		}
	}
	if parent.Mode&syscall.S_IFMT != syscall.S_IFDIR || parent.Mode&07777 != 0700 ||
		int(parent.Uid) != os.Geteuid() || int(parent.Gid) != os.Getegid() ||
		parent.Dev != root.Dev || parent.Ino == root.Ino || parent.Ino == work.Ino ||
		parent.Ino == 0 || parent.Nlink < 2 || parent.Dev != after.Dev || parent.Ino != after.Ino ||
		parent.Mode != after.Mode || parent.Uid != after.Uid || parent.Gid != after.Gid ||
		parent.Nlink != after.Nlink || parent.Size != after.Size || parent.Mtim != after.Mtim || parent.Ctim != after.Ctim ||
		named.Dev != work.Dev || named.Ino != work.Ino || named.Mode != work.Mode ||
		named.Uid != work.Uid || named.Gid != work.Gid || named.Nlink != work.Nlink {
		return refuse(errRetainIdentity)
	}
	for _, unique := range [...]bool{false, true} {
		if _, err := budget.remaining(true); err != nil {
			return nil, err
		}
		rootMount, err := retainDomainMountID(domainFD, unique, held.ops.mountID)
		if err != nil {
			return nil, err
		}
		workMount, err := retainDomainMountID(workFD, unique, held.ops.mountID)
		if err != nil {
			return nil, err
		}
		if rootMount != workMount {
			return nil, retainLeaf("BD-DOMAIN:prepare:domain:root:mount:identity", errRetainIdentity)
		}
	}
	if err := held.releaseReady(budget); err != nil {
		return nil, err
	}
	if err := syscall.Flock(workFD, syscall.LOCK_SH|syscall.LOCK_NB); err != nil {
		return nil, retainLeaf("BD-AUTHORITY:execution:work:flock:shared_holder:status", err)
	}
	data := encodeJSON([13]string{"placement1", launch.manifest, launch.epoch, launch.role, launch.slot, launch.run,
		launch.attempt, domain.root[0], domain.root[1], domain.root[2], strconv.FormatUint(work.Ino, 10), domain.fs[8], domain.fs[9]})
	if len(data) > 2048 {
		return nil, retainLeaf("BC-PLACEMENT:prepare:parent_root:context:literal:shape", errRetainCap)
	}
	if _, err := budget.remaining(true); err != nil {
		return nil, err
	}
	return data, nil
}

func retainPlacementAction(args, environ []string, stdout, stderr io.Writer, ops retainOps, expected retainExpectedPublication) int {
	if len(args) != 5 {
		_ = reportRetainFailure(stderr, retainLeaf("BD-AUTHORITY:prepare:budget:validate:helper_pair:shape", errRetainIdentity)) // the exit status is the report
		return 1
	}
	held := &retainHeldInput{ops: ops, borrowed: true, stdout: stdout, stderr: stderr}
	budget, disposition, err := retainHelperInput(held, args[:3], environ, expected)
	if budget == nil {
		_ = reportRetainFailure(stderr, err) // the exit status is the report
		return 1
	}
	if err != nil || disposition != retainSettled {
		return held.finish(disposition, budget, err)
	}
	_, err = parseRetainExpectedPublication(args[3])
	if err == nil && args[3] != expected.raw {
		err = retainLeaf("BD-AUTHORITY:prepare:context:validate:actual_binding:identity", errRetainIdentity)
	}
	if err == nil {
		err = retainCompareContext(held.owner.launch, args[3], args[4])
	}
	if err != nil {
		return held.finish(retainSettled, budget, err)
	}
	disposition, observed := held.perform(retainObservation, budget, true, func() retainActionResult {
		data, err := retainPlacementValue(held, 5, budget)
		return retainActionResult{data: data, err: err}
	})
	if observed.err != nil || disposition != retainSettled {
		return held.finish(disposition, budget, observed.err)
	}
	disposition, output := held.perform(retainOutput, budget, true, func() retainActionResult {
		return retainActionResult{err: retainCompleteWrite(stdout, observed.data)}
	})
	return held.finish(disposition, budget, output.err)
}

func retainHelperDeclaration(held *retainHeldInput, args, environ []string, expected retainExpectedPublication) (*retainBudget, error) {
	if len(args) != 3 {
		return nil, retainLeaf("BD-AUTHORITY:prepare:budget:validate:helper_pair:shape", errRetainIdentity)
	}
	budget, err := newRetainBudget(args[0], args[1], clockGettime)
	if err != nil {
		return nil, retainLeaf("BD-AUTHORITY:prepare:budget:validate:helper_pair:shape", err)
	}
	if err := retainOriginalPair(environ, args[0], args[1]); err != nil {
		return budget, err
	}
	held.owner.launch, err = parseRetainLaunch(args[2])
	if err != nil {
		return budget, retainLeaf("BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", err)
	}
	if held.owner.launch.purpose == "acquire" {
		held.owner.expected, err = retainExpectedEnvironment(environ)
		if err != nil {
			return budget, err
		}
		if held.owner.expected != expected {
			return budget, retainLeaf(
				"BD-AUTHORITY:prepare:context:validate:actual_binding:identity", errRetainIdentity)
		}
		held.owner.context = expected.context
		if _, err := retainContext(held.owner.context, held.owner.launch); err != nil {
			return budget, retainLeaf(
				"BD-AUTHORITY:prepare:context:validate:actual_binding:identity", err)
		}
	} else {
		if expected.kind != retainExpectedNotApplicable {
			return budget, retainLeaf(
				"BD-AUTHORITY:prepare:context:validate:original_record:shape", errRetainIdentity)
		}
		held.owner.expected = expected
		for _, entry := range environ {
			if strings.HasPrefix(entry, "BOXSET_BENCH_ORIGINAL_CONTEXT7=") {
				return budget, retainLeaf("BD-AUTHORITY:prepare:context:validate:original_record:shape", errRetainIdentity)
			}
		}
	}
	return budget, nil
}

func retainHelperInput(held *retainHeldInput, args, environ []string, expected retainExpectedPublication) (*retainBudget, retainActionDisposition, error) {
	budget, err := retainHelperDeclaration(held, args, environ, expected)
	if err != nil {
		return budget, retainSettled, err
	}
	disposition, result := held.perform(retainConstruction, budget, true, func() retainActionResult {
		return retainActionResult{err: validateRetainInput(held, budget)}
	})
	return budget, disposition, result.err
}

func retainRunnerEnvironment(environ []string, owner retainOwnerInput, d, r string) []string {
	var result []string
	for _, entry := range environ {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		switch key {
		case "PATH", "HOME", "TZ", "LANG", "LC_ALL", "DOCKER_HOST", "DOCKER_CONTEXT",
			"BOXSET_BENCH_CONFIG", "BOXSET_BENCH_CGROUP_PARENT", "BOXSET_CLOSURE_IMAGE":
			result = append(result, entry)
		}
	}
	result = append(result, retainBudgetEnv+"="+d+":"+r, "TMPDIR="+owner.roots[2])
	if owner.launch.purpose == "acquire" {
		result = append(result, "BOXSET_BENCH_ORIGINAL_CONTEXT7="+owner.expected.raw)
	}
	return result
}

type retainCustodyHolder struct {
	state, container string
	pid, start       uint64
}

type retainCustodyFacts struct {
	work       [4]uint64
	generation int64
	finalizer  int
	closure    string
	holders    [3]retainCustodyHolder
}

func (facts retainCustodyFacts) settled() bool {
	if facts.finalizer != 0 || facts.closure != "closed" {
		return false
	}
	for _, holder := range facts.holders {
		if holder.state != "unused" && holder.state != "closed" {
			return false
		}
	}
	return true
}

func retainCustody(data []byte, owner retainOwnerInput) (retainCustodyFacts, error) {
	var facts retainCustodyFacts
	if len(data) == 0 || len(data) > 8192 {
		return facts, errRetainCap
	}
	var fields []json.RawMessage
	if json.Unmarshal(data, &fields) != nil || len(fields) != 17 {
		return facts, errRetainIdentity
	}
	bound := true
	expected := []string{"custody1", owner.launch.origin, owner.launch.manifest, owner.launch.epoch, owner.launch.role,
		owner.launch.slot, owner.launch.run, owner.launch.attempt}
	for i, want := range expected {
		var value string
		if json.Unmarshal(fields[i], &value) != nil {
			return facts, errRetainIdentity
		}
		valid := false
		switch i {
		case 0:
			valid = value == "custody1"
		case 1, 7:
			valid = validLowerHex(value, 32)
		case 2:
			valid = validLowerHex(value, 64)
		case 3, 5:
			valid = retainOwnerToken(value)
		case 4:
			valid = len(value) == 2 && value[0] == 'W' && value[1] >= '1' && value[1] <= '7'
		case 6:
			valid = validRetainRun(value)
		}
		if !valid {
			return facts, errRetainIdentity
		}
		bound = bound && value == want
	}
	context, err := retainContext(owner.context, owner.launch)
	if err != nil {
		return facts, err
	}
	for i, want := range []string{context.Image, context.Inputs, context.Protocol, context.Fixture, context.Build} {
		var value string
		if json.Unmarshal(fields[8+i], &value) != nil ||
			i == 0 && !validRetainImage(value) || i != 0 && !validLowerHex(value, 64) {
			return facts, errRetainIdentity
		}
		bound = bound && value == want
	}
	var work [4]string
	if retainStringTuple(fields[13], work[:]) != nil {
		return facts, errRetainIdentity
	}
	for i, value := range work {
		n, err := retainUnsigned(value)
		if err != nil {
			return facts, err
		}
		facts.work[i] = n
	}
	if json.Unmarshal(fields[14], &facts.generation) != nil || facts.generation < 1 ||
		string(fields[14]) != fmt.Sprint(facts.generation) {
		return facts, errRetainIdentity
	}
	var finalizer []json.RawMessage
	if json.Unmarshal(fields[15], &finalizer) != nil || len(finalizer) != 2 {
		return facts, errRetainIdentity
	}
	if string(finalizer[0]) == `"unknown"` {
		facts.finalizer = -1
	} else if json.Unmarshal(finalizer[0], &facts.finalizer) != nil || facts.finalizer < 0 || facts.finalizer > 255 ||
		string(finalizer[0]) != fmt.Sprint(facts.finalizer) {
		return facts, errRetainIdentity
	}
	if json.Unmarshal(finalizer[1], &facts.closure) != nil || facts.closure != "closed" && facts.closure != "unknown" {
		return facts, errRetainIdentity
	}
	var holders [][]json.RawMessage
	if json.Unmarshal(fields[16], &holders) != nil || len(holders) != 3 {
		return facts, errRetainIdentity
	}
	for i, role := range []string{"input_reader", "measured", "sampler"} {
		if len(holders[i]) != 3 {
			return facts, errRetainIdentity
		}
		holder := &facts.holders[i]
		var gotRole string
		if json.Unmarshal(holders[i][0], &gotRole) != nil || gotRole != role ||
			json.Unmarshal(holders[i][1], &holder.state) != nil {
			return facts, errRetainIdentity
		}
		switch holder.state {
		case "unused":
			if string(holders[i][2]) != `"none"` {
				return facts, errRetainIdentity
			}
		case "closed", "unknown":
			if role == "sampler" {
				var identity [2]string
				if retainStringTuple(holders[i][2], identity[:]) != nil {
					return facts, errRetainIdentity
				}
				for j, value := range identity {
					n, err := retainUnsigned(value)
					if err != nil || n == 0 {
						return facts, errRetainIdentity
					}
					if j == 0 {
						holder.pid = n
					} else {
						holder.start = n
					}
				}
			} else {
				if json.Unmarshal(holders[i][2], &holder.container) != nil || !validLowerHex(holder.container, 64) {
					return facts, errRetainIdentity
				}
			}
		default:
			return facts, errRetainIdentity
		}
	}
	var canonical []any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if decoder.Decode(&canonical) != nil || !bytes.Equal(encodeJSON(canonical), data) {
		return facts, errRetainIdentity
	}
	if !bound {
		return facts, errRetainCustodyBinding
	}
	return facts, nil
}

func retainEncodeCustody(facts retainCustodyFacts, owner retainOwnerInput) ([]byte, error) {
	context, err := retainContext(owner.context, owner.launch)
	if err != nil {
		return nil, err
	}
	var work [4]string
	for i, value := range facts.work {
		work[i] = strconv.FormatUint(value, 10)
	}
	var finalizer any = facts.finalizer
	if facts.finalizer == -1 {
		finalizer = "unknown"
	}
	var holders [3][3]any
	for i, role := range [...]string{"input_reader", "measured", "sampler"} {
		holder := facts.holders[i]
		var identity any = "none"
		if holder.state != "unused" {
			if i == 2 {
				identity = [2]string{strconv.FormatUint(holder.pid, 10), strconv.FormatUint(holder.start, 10)}
			} else {
				identity = holder.container
			}
		}
		holders[i] = [3]any{role, holder.state, identity}
	}
	launch := owner.launch
	data := encodeJSON([]any{"custody1", launch.origin, launch.manifest, launch.epoch, launch.role, launch.slot,
		launch.run, launch.attempt, context.Image, context.Inputs, context.Protocol, context.Fixture, context.Build,
		work, facts.generation, [2]any{finalizer, facts.closure}, holders})
	if len(data) > 8192 {
		return nil, errRetainCap
	}
	return data, nil
}

func retainCustodyAction(args, environ []string, stdin io.Reader, stderr io.Writer, ops retainOps, expected retainExpectedPublication) int {
	held := &retainHeldInput{ops: ops, borrowed: true, stdin: stdin, stderr: stderr}
	budget, disposition, err := retainHelperInput(held, args, environ, expected)
	if budget == nil {
		_ = reportRetainFailure(stderr, err) // the exit status is the report
		return 1
	}
	if err != nil || disposition != retainSettled {
		return held.finish(disposition, budget, err)
	}
	if held.owner.launch.purpose != "acquire" {
		return held.finish(retainSettled, budget, retainLeaf(
			"BD-AUTHORITY:retention:custody:validate:original_facts:shape", errRetainIdentity))
	}
	data, disposition, err := held.readInput(8192, budget)
	if err != nil || disposition != retainSettled {
		return held.finish(disposition, budget, err)
	}
	facts, err := retainCustody(data, held.owner)
	if err != nil {
		return held.finish(retainSettled, budget, retainLeaf(
			"BD-AUTHORITY:retention:custody:validate:original_facts:shape", err))
	}
	data, err = retainEncodeCustody(facts, held.owner)
	if err != nil {
		return held.finish(retainSettled, budget, retainLeaf(
			"BD-AUTHORITY:retention:custody:validate:original_facts:shape", err))
	}
	disposition, output := held.perform(retainOutput, budget, true, func() retainActionResult {
		n, err := ops.nativeWrite(19, data)
		if err == nil && n != len(data) {
			err = io.ErrShortWrite
		}
		return retainActionResult{err: retainLeaf("BD-AUTHORITY:retention:custody:write:original_frame:write", err)}
	})
	return held.finish(disposition, budget, output.err)
}

// shortcut: fixed Linux/amd64 ABI keeps cold target stdlib-only; revisit if host-redact changes.
type retainRunnerSiginfo struct {
	signo, errno, code int32
	_                  [4]byte
	pid                int32
	uid                uint32
	status             int32
	_                  [100]byte
}

func retainRunnerWaitid(pid int, info *retainRunnerSiginfo) error {
	if runtime.GOARCH != "amd64" || pid <= 0 || info == nil {
		return errRetainIdentity
	}
	*info = retainRunnerSiginfo{}
	_, _, errno := syscall.Syscall6(syscall.SYS_WAITID, 1, uintptr(pid),
		uintptr(unsafe.Pointer(info)), syscall.WEXITED|syscall.WNOWAIT|syscall.WNOHANG, 0, 0)
	runtime.KeepAlive(info)
	if errno != 0 {
		return errno
	}
	return nil
}

func retainRunnerTerminal(info *retainRunnerSiginfo, pid int) (bool, error) {
	if info.signo == 0 {
		if info.errno != 0 || info.code != 0 || info.pid != 0 || info.uid != 0 || info.status != 0 {
			return false, errRetainIdentity
		}
		return false, nil
	}
	if info.signo != int32(syscall.SIGCHLD) || info.errno != 0 || int(info.pid) != pid ||
		info.code < 1 || info.code > 3 || info.status < 0 ||
		info.code == 1 && info.status > 255 || info.code != 1 && (info.status == 0 || info.status > 64) {
		return false, errRetainIdentity
	}
	return true, nil
}

type retainDiagnosticSink struct {
	writer io.Writer
	err    error
}

func (sink *retainDiagnosticSink) Write(data []byte) (int, error) {
	n, err := sink.writer.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		sink.err = errors.Join(sink.err, retainLeaf(
			"BD-AUTHORITY:execution:runner:write:diagnostic_sink:write", err))
	}
	return n, err
}

func retainRunnerReaper(ops retainOps) error {
	var action retainNativeAction
	query := ops.signalAction
	if query == nil {
		query = retainNativeSignalAction
	}
	err := query(int(syscall.SIGCHLD), nil, &action)
	if err == nil && (action.handler == 1 || action.flags&2 != 0) {
		err = errRetainIdentity
	}
	return retainLeaf("BD-AUTHORITY:execution:runner:observe:reaper_identity:identity", err)
}

func (h *retainHeldInput) runnerFailures() error {
	var failures [3]error
	for i, phase := range [...]retainActionPhase{retainStdin, retainCustodyRead, retainDiagnosticRead} {
		h.receive(phase)
		failures[i] = h.actions[phase].result.err
	}
	return errors.Join(failures[:]...)
}

func retainLaunchRunner(h *retainHeldInput, budget *retainBudget, d, r string, argv, environ []string,
	stdout, stderr io.Writer) (retainActionDisposition, error) {
	lifetime, err := budget.timeLimit(false)
	if err != nil {
		return retainHeldUntilExit, err
	}
	operation, err := budget.timeLimit(true)
	if err != nil {
		return retainHeldUntilExit, err
	}
	disposition, setup := h.perform(retainLaunchSetup, budget, true, func() retainActionResult {
		if err := retainRunnerReaper(h.ops); err != nil {
			return retainActionResult{err: err}
		}
		if _, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, 36, 1, 0, 0, 0, 0); errno != 0 {
			return retainActionResult{err: retainLeaf(
				"BD-AUTHORITY:execution:runner:observe:reaper_identity:identity", errno)}
		}
		if h.owner.launch.purpose == "acquire" {
			if err := h.createQNamespace(budget); err != nil {
				return retainActionResult{err: err}
			}
		}
		for i, role := range [...]string{"internal_launch", "child_stdin", "custody", "runner_diagnostic"} {
			if role == "custody" && h.owner.launch.purpose == "prepare" {
				continue
			}
			deadline := operation
			if i >= 2 {
				deadline = lifetime
			}
			var err error
			h.pipes[i], err = retainNewPipe(role, deadline, h.ops)
			if err != nil {
				return retainActionResult{err: err}
			}
		}
		return retainActionResult{}
	})
	if setup.err != nil || disposition != retainSettled {
		return disposition, setup.err
	}
	if disposition, err := retainInternalLaunch(h, budget); err != nil || disposition != retainSettled {
		return disposition, err
	}
	input, custody, diagnostic := h.pipes[1], h.pipes[2], h.pipes[3]
	values, ok := selectValues(environ)
	if !ok {
		return retainSettled, retainLeaf("BD-AUTHORITY:prepare:launch:validate:owner:identity", errRetainIdentity)
	}
	h.cmd = exec.Command("/bin/sh", append([]string{"/proc/self/fd/18"}, argv...)...)
	cmd := h.cmd
	cmd.Env = retainRunnerEnvironment(environ, h.owner, d, r)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stdin = input.read.file
	cmd.Stdout, cmd.Stderr = diagnostic.write.file, diagnostic.write.file
	extraCount := 16
	if custody != nil {
		extraCount = 39
	}
	cmd.ExtraFiles = make([]*os.File, extraCount)
	cmd.ExtraFiles[0], cmd.ExtraFiles[1] = h.files[0], h.checker
	for i := range 11 {
		cmd.ExtraFiles[i+3] = h.files[i+1]
	}
	cmd.ExtraFiles[15] = h.files[12]
	if custody != nil {
		cmd.ExtraFiles[16] = custody.write.file
		copy(cmd.ExtraFiles[17:], h.q[:])
	}
	if err := h.begin(retainDiagnosticRead, budget, false, func() retainActionResult {
		sink := retainDiagnosticSink{writer: stderr}
		status := redactStream(newAutomaton(values), streamOpts{capN: 262144, raw: -1, tail: -1},
			diagnostic.read.file, &sink)
		var err error
		if status != 0 {
			err = retainLeaf("BD-AUTHORITY:execution:runner:observe:diagnostic_drain:status", errRetainIdentity)
		}
		return retainActionResult{status: status, err: errors.Join(err, sink.err, diagnostic.read.close())}
	}); err != nil {
		return retainHeldUntilExit, err
	}
	if custody != nil {
		if err := h.begin(retainCustodyRead, budget, false, func() retainActionResult {
			data, err := h.readFile(custody.read.file, 8192, budget)
			return retainActionResult{data: data, err: errors.Join(
				retainLeaf("BD-AUTHORITY:retention:custody:read:original_frame:read", err), custody.read.close())}
		}); err != nil {
			return retainHeldUntilExit, err
		}
	}
	disposition, started := h.perform(retainStart, budget, true, func() retainActionResult {
		start := h.ops.startClient
		if start == nil {
			start = retainStartClient
		}
		pid, err := start(cmd)
		return retainActionResult{status: pid, err: retainLeaf(
			"BD-AUTHORITY:prepare:runner:spawn:held_shell:status", err)}
	})
	if disposition != retainSettled {
		return disposition, errors.Join(started.err, h.runnerFailures())
	}
	disposition, copies := h.perform(retainParentRelease, budget, true, func() retainActionResult {
		err := errors.Join(input.read.close(), diagnostic.write.close())
		if custody != nil {
			err = errors.Join(err, custody.write.close())
		}
		if started.err != nil {
			err = errors.Join(err, input.write.close())
		}
		return retainActionResult{err: err}
	})
	if disposition != retainSettled {
		return disposition, errors.Join(started.err, copies.err, h.runnerFailures())
	}
	if started.err != nil {
		for _, phase := range [...]retainActionPhase{retainCustodyRead, retainDiagnosticRead} {
			if h.actions[phase].started {
				var awaited retainActionResult
				disposition, awaited = h.await(phase, budget, true)
				if disposition != retainSettled {
					if err := h.actions[phase].result.err; err != nil && errors.Is(awaited.err, err) {
						h.actions[phase].result.err = nil
					}
					return disposition, errors.Join(started.err, copies.err, awaited.err, h.runnerFailures())
				}
			}
		}
		return retainSettled, errors.Join(started.err, copies.err, h.runnerFailures())
	}
	pid := started.status
	if cmd.Process == nil || pid <= 0 || cmd.Process.Pid != pid {
		return retainHeldUntilExit, retainLeaf(
			"BD-AUTHORITY:execution:runner:observe:reaper_identity:identity", errRetainIdentity)
	}
	if err := h.begin(retainStdin, budget, true, func() retainActionResult {
		var err error
		if copies.err == nil {
			err = retainLeaf("BD-AUTHORITY:prepare:launch:write:child_stdin:write",
				h.writeFile(input.write.file, []byte(h.owner.launch.raw), budget))
		}
		return retainActionResult{err: errors.Join(err, input.write.close())}
	}); err != nil {
		return retainHeldUntilExit, err
	}
	waitid := h.ops.waitid
	if waitid == nil {
		waitid = retainRunnerWaitid
	}
	var signalErr error
	signaled := false
	for {
		left, err := budget.remaining(false)
		if err != nil {
			return retainHeldUntilExit, errors.Join(copies.err, signalErr, h.runnerFailures(), err,
				retainLeaf("BD-AUTHORITY:execution:runner:observe:invocation_closure:status", errRetainDeadline))
		}
		if err := retainRunnerReaper(h.ops); err != nil {
			return retainHeldUntilExit, errors.Join(copies.err, signalErr, h.runnerFailures(), err)
		}
		var info retainRunnerSiginfo
		if err := waitid(pid, &info); err != nil {
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			id := "BD-AUTHORITY:execution:runner:waitid:original_child:read"
			if errors.Is(err, syscall.ECHILD) {
				id = "BD-AUTHORITY:execution:runner:observe:reaper_identity:identity"
			}
			return retainHeldUntilExit, errors.Join(copies.err, signalErr, h.runnerFailures(), retainLeaf(id, err))
		}
		terminal, err := retainRunnerTerminal(&info, pid)
		if err != nil {
			return retainHeldUntilExit, errors.Join(copies.err, signalErr, h.runnerFailures(), retainLeaf(
				"BD-AUTHORITY:execution:runner:validate:wait_observation:shape", err))
		}
		if terminal {
			break
		}
		if !signaled && (copies.err != nil || h.runnerFailures() != nil) {
			if _, err := budget.remaining(false); err != nil {
				return retainHeldUntilExit, errors.Join(copies.err, h.runnerFailures(), err)
			}
			signaled = true
			signal := h.ops.signalClient
			if signal == nil {
				signal = func(pid int, sig syscall.Signal) error { return syscall.Kill(-pid, sig) }
			}
			signalErr = retainLeaf("BD-AUTHORITY:execution:runner:signal:original_group:status",
				signal(pid, syscall.SIGKILL))
		}
		if left > time.Millisecond {
			left = time.Millisecond
		}
		time.Sleep(left)
	}
	// Observation pins the unreaped leader; no numeric signal is issued beyond this point.
	disposition, waited := h.perform(retainWait, budget, false, func() retainActionResult {
		err := cmd.Wait()
		status := procStatus(cmd.ProcessState, err)
		var exitError *exec.ExitError
		if status >= 0 && status <= 255 && (err == nil || errors.As(err, &exitError)) {
			err = nil
		} else {
			err = retainLeaf("BD-AUTHORITY:execution:runner:wait:original_child:status", err)
			if err == nil {
				err = retainLeaf("BD-AUTHORITY:execution:runner:wait:original_child:status", errRetainIdentity)
			}
		}
		return retainActionResult{status: status, err: err}
	})
	if disposition != retainSettled || waited.err != nil {
		return retainHeldUntilExit, errors.Join(copies.err, signalErr, h.runnerFailures(), waited.err)
	}
	for _, phase := range [...]retainActionPhase{retainStdin, retainCustodyRead, retainDiagnosticRead} {
		if h.actions[phase].started {
			var awaited retainActionResult
			disposition, awaited = h.await(phase, budget, false)
			if disposition != retainSettled {
				if err := h.actions[phase].result.err; err != nil && errors.Is(awaited.err, err) {
					h.actions[phase].result.err = nil
				}
				return disposition, errors.Join(copies.err, signalErr, awaited.err, h.runnerFailures())
			}
		}
	}
	disposition, closed := h.perform(retainClosure, budget, false, func() retainActionResult {
		var status syscall.WaitStatus
		child, err := syscall.Wait4(-1, &status, syscall.WNOHANG, nil)
		if child == -1 && errors.Is(err, syscall.ECHILD) {
			return retainActionResult{}
		}
		// An adopted status cannot replace the missing original descendant result.
		return retainActionResult{status: int(status), err: retainLeaf(
			"BD-AUTHORITY:execution:runner:observe:invocation_closure:status", errors.Join(err, errRetainIdentity))}
	})
	result := errors.Join(copies.err, signalErr, h.runnerFailures(), closed.err)
	if disposition != retainSettled || closed.err != nil {
		return retainHeldUntilExit, result
	}
	capture, healthy := "not_applicable", true
	var custodyFrame any
	if custody != nil {
		captured := h.actions[retainCustodyRead].result
		capture, healthy = "failed", false
		if captured.err == nil {
			facts, err := retainCustody(captured.data, h.owner)
			if err != nil {
				id := "BD-AUTHORITY:retention:custody:validate:canonical:shape"
				if errors.Is(err, errRetainCustodyBinding) {
					id = "BD-AUTHORITY:retention:custody:validate:binding:identity"
				}
				result = errors.Join(result, retainLeaf(id, err))
			} else {
				capture, healthy, custodyFrame = "complete", facts.settled(), string(captured.data)
			}
		}
	}
	frame := encodeJSON([]any{"launch-result1", h.owner.launch.raw, waited.status, "closed", capture, custodyFrame})
	if len(frame) > 16384 {
		return retainSettled, errors.Join(result, retainLeaf(
			"BD-AUTHORITY:retention:result:encode:bounded_frame:shape", errRetainCap))
	}
	disposition, output := h.perform(retainOutput, budget, false, func() retainActionResult {
		return retainActionResult{err: retainCheckedOutput(h, budget, stdout, frame,
			"BD-AUTHORITY:retention:result:write:live_frame:write", "BD-AUTHORITY:retention:result:close:live_frame:status")}
	})
	result = errors.Join(result, output.err)
	if waited.status != 0 || !healthy {
		result = errors.Join(result, errors.New("runner failed"))
	}
	return disposition, result
}

type retainFrameResult struct {
	read, write   error
	shape, bounds bool
}

func retainArchiveNumber(field []byte) (uint64, bool) {
	field = bytes.Trim(field, " \x00")
	if len(field) == 0 {
		return 0, true
	}
	var value uint64
	for _, digit := range field {
		if digit < '0' || digit > '7' || value > (^uint64(0)-uint64(digit-'0'))/8 {
			return 0, false
		}
		value = value*8 + uint64(digit-'0')
	}
	return value, true
}

func retainArchiveHeader(header *[512]byte) (string, uint64, bool) {
	checksum, ok := retainArchiveNumber(header[148:156])
	if !ok {
		return "", 0, false
	}
	var sum uint64
	for i, value := range header {
		if i >= 148 && i < 156 {
			value = ' '
		}
		sum += uint64(value)
	}
	if sum != checksum || string(header[257:263]) != "ustar\x00" || string(header[263:265]) != "00" {
		return "", 0, false
	}
	for _, value := range header[345:] {
		if value != 0 {
			return "", 0, false
		}
	}
	end := bytes.IndexByte(header[:100], 0)
	if end < 1 {
		return "", 0, false
	}
	for _, value := range header[end:100] {
		if value != 0 {
			return "", 0, false
		}
	}
	for _, field := range [][]byte{header[100:108], header[108:116], header[116:124], header[136:148],
		header[329:337], header[337:345]} {
		if _, ok := retainArchiveNumber(field); !ok {
			return "", 0, false
		}
	}
	size, ok := retainArchiveNumber(header[124:136])
	return string(header[:end]), size, ok
}

// Streams are borrowed; only the pipeline owner can join processes or release endpoints.
func retainFrameArchive(input io.Reader, output io.Writer, name string, cap int64) (result retainFrameResult) {
	if name == "" || len(name) > 100 || strings.ContainsAny(name, "/\x00") || cap < 0 || cap > 33554432 {
		result.shape = true
		return result
	}
	source := bufio.NewReaderSize(io.LimitReader(input, 1048576+2048+(cap+511)/512*512+1), 32768)
	full := func(data []byte) bool {
		_, err := io.ReadFull(source, data)
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			result.shape = true
		} else if err != nil {
			result.read = err
		}
		return err == nil
	}
	next := func() (byte, bool) {
		value, err := source.ReadByte()
		if err == io.EOF {
			result.shape = true
		} else if err != nil {
			result.read = err
		}
		return value, err == nil
	}
	var header, scratch [512]byte
	padding := func(size uint64) bool {
		count := (512 - size%512) % 512
		if !full(scratch[:count]) {
			return false
		}
		for _, value := range scratch[:count] {
			if value != 0 {
				result.shape = true
				return false
			}
		}
		return true
	}
	if !full(header[:]) {
		return result
	}
	entry, size, valid := retainArchiveHeader(&header)
	if !valid {
		result.shape = true
		return result
	}
	if header[156] == 'x' {
		if entry != "PaxHeaders.0/"+name || size == 0 {
			result.shape = true
			return result
		}
		if size > 1048576 {
			result.bounds = true
			return result
		}
		remaining, previous := size, ""
		for remaining > 0 {
			var length uint64
			consumed := uint64(0)
			for {
				value, ok := next()
				if !ok {
					return result
				}
				consumed++
				if value == ' ' {
					break
				}
				if value < '0' || value > '9' || consumed == 1 && value == '0' || consumed > 7 {
					result.shape = true
					return result
				}
				length = length*10 + uint64(value-'0')
			}
			if length > remaining || length < consumed+3 {
				result.shape = true
				return result
			}
			var key [64]byte
			keySize := 0
			for {
				value, ok := next()
				if !ok {
					return result
				}
				consumed++
				if consumed >= length || keySize == len(key) {
					result.shape = true
					return result
				}
				if value == '=' {
					break
				}
				key[keySize] = value
				keySize++
			}
			current := string(key[:keySize])
			if current <= previous || current != "uid" && current != "gid" && current != "mtime" &&
				current != "SCHILY.xattr.security.capability" {
				result.shape = true
				return result
			}
			previous = current
			valueSize := length - consumed - 1
			var number [64]byte
			if current != "SCHILY.xattr.security.capability" {
				if valueSize == 0 || valueSize > uint64(len(number)) || !full(number[:valueSize]) {
					if result.read == nil {
						result.shape = true
					}
					return result
				}
				value := string(number[:valueSize])
				if current == "mtime" {
					seconds, fraction, fractional := strings.Cut(value, ".")
					_, err := strconv.ParseInt(seconds, 10, 64)
					if err != nil || fractional && (len(fraction) == 0 || len(fraction) > 9 ||
						strings.IndexFunc(fraction, func(r rune) bool { return r < '0' || r > '9' }) >= 0) {
						result.shape = true
						return result
					}
				} else if _, err := strconv.ParseUint(value, 10, 32); err != nil {
					result.shape = true
					return result
				}
			} else {
				for valueSize > 0 {
					chunk := min(valueSize, uint64(len(scratch)))
					if !full(scratch[:chunk]) {
						return result
					}
					valueSize -= chunk
				}
			}
			value, ok := next()
			if !ok {
				return result
			}
			if value != '\n' {
				result.shape = true
				return result
			}
			remaining -= length
		}
		if !padding(size) || !full(header[:]) {
			return result
		}
		entry, size, valid = retainArchiveHeader(&header)
	}
	if !valid || entry != name || header[156] != '0' && header[156] != 0 {
		result.shape = true
		return result
	}
	for _, value := range header[157:257] {
		if value != 0 {
			result.shape = true
			return result
		}
	}
	if size > uint64(cap) {
		result.bounds = true
		return result
	}
	clear(header[:])
	copy(header[:100], name)
	copy(header[100:108], "0000600\x00")
	copy(header[108:116], "0000000\x00")
	copy(header[116:124], "0000000\x00")
	sizeField := strconv.AppendUint(scratch[:0], size, 8)
	for i := 124; i < 135-len(sizeField); i++ {
		header[i] = '0'
	}
	copy(header[135-len(sizeField):135], sizeField)
	copy(header[136:148], "00000000000\x00")
	copy(header[148:156], "        ")
	header[156] = '0'
	copy(header[257:265], "ustar\x0000")
	var checksum uint64
	for _, value := range header {
		checksum += uint64(value)
	}
	digits := strconv.AppendUint(scratch[:0], checksum, 8)
	for i := 148; i < 154-len(digits); i++ {
		header[i] = '0'
	}
	copy(header[154-len(digits):154], digits)
	header[155] = ' '
	write := func(data []byte) bool {
		result.write = retainCompleteWrite(output, data)
		return result.write == nil
	}
	if !write(header[:]) {
		return result
	}
	for remaining := size; remaining > 0; {
		count := min(remaining, uint64(len(scratch)))
		if !full(scratch[:count]) || !write(scratch[:count]) {
			return result
		}
		remaining -= count
	}
	if !padding(size) {
		return result
	}
	clear(scratch[:])
	if !write(scratch[:(512-size%512)%512]) {
		return result
	}
	for range 2 {
		if !full(header[:]) {
			return result
		}
		for _, value := range header {
			if value != 0 {
				result.shape = true
				return result
			}
		}
	}
	if _, err := source.ReadByte(); err != io.EOF {
		if err == nil {
			result.shape = true
		} else {
			result.read = err
		}
		return result
	}
	if write(scratch[:]) {
		write(scratch[:])
	}
	return result
}

func retainOpenAt(fd int, path string, flags int, mode os.FileMode, ops retainOps) (*os.File, error) {
	if ops.openAt != nil {
		return ops.openAt(fd, path, flags, mode)
	}
	if runtime.GOARCH != "amd64" || path == "" || len(path) > 4096 || filepath.IsAbs(path) ||
		filepath.Clean(path) != path || path == ".." || strings.HasPrefix(path, "../") {
		return nil, errRetainIdentity
	}
	name, err := syscall.BytePtrFromString(path)
	if err != nil {
		return nil, err
	}
	how := [3]uint64{uint64(flags), uint64(mode.Perm()), 0x0f}
	result, _, errno := syscall.Syscall6(437, uintptr(fd), uintptr(unsafe.Pointer(name)),
		uintptr(unsafe.Pointer(&how)), unsafe.Sizeof(how), 0, 0)
	runtime.KeepAlive(name)
	runtime.KeepAlive(how)
	if errno != 0 {
		return nil, errno
	}
	return os.NewFile(result, path), nil
}

type retainPurgeOriginal struct {
	Custody       string          `json:"custody"`
	RunnerExit    json.RawMessage `json:"runner_exit"`
	RunnerClosure string          `json:"runner_closure"`
	Transcript    string          `json:"transcript_sha256"`
}

type retainPurgeRequest struct {
	Schema   int                 `json:"schema"`
	Kind     string              `json:"kind"`
	Launch   string              `json:"launch"`
	Grant    [13]string          `json:"grant"`
	Original retainPurgeOriginal `json:"original"`
}

func decodeRetainPurge(data []byte) (retainPurgeRequest, int, error) {
	var request retainPurgeRequest
	if len(data) == 0 || len(data) > 16384 || decodeRetainCanonical(data, &request) != nil ||
		request.Schema != 1 || request.Kind != "purge1" {
		return request, -1, errRetainIdentity
	}
	if _, err := parseRetainLaunch(request.Launch); err != nil {
		return request, -1, err
	}
	g := request.Grant
	if !validLowerHex(g[0], 32) || !retainOwnerToken(g[1]) || !validRetainRun(g[2]) ||
		!validLowerHex(g[3], 32) || !retainOwnerToken(g[4]) || !retainOwnerToken(g[6]) ||
		!validLowerHex(g[11], 64) || !validLowerHex(g[12], 64) {
		return request, -1, errRetainIdentity
	}
	role := false
	for _, name := range retainDomainRoles {
		role = role || name == g[5]
	}
	if !role {
		return request, -1, errRetainIdentity
	}
	for i, value := range g[7:11] {
		n, err := retainUnsigned(value)
		if err != nil || i < 2 && n > 4294967295 || i >= 2 && n == 0 {
			return request, -1, errRetainIdentity
		}
	}
	if len(request.Original.Custody) == 0 || len(request.Original.Custody) > 8192 ||
		!validLowerHex(request.Original.Transcript, 64) ||
		request.Original.RunnerClosure != "closed" && request.Original.RunnerClosure != "unknown" {
		return request, -1, errRetainIdentity
	}
	status := -1
	if !bytes.Equal(request.Original.RunnerExit, []byte(`"unknown"`)) {
		value, err := retainUnsigned(string(request.Original.RunnerExit))
		if err != nil || value > 255 {
			return request, -1, errRetainIdentity
		}
		status = int(value)
	}
	return request, status, nil
}

func retainPurgeAcknowledgement(held *retainHeldInput, request retainPurgeRequest, facts retainCustodyFacts,
	status int, budget *retainBudget) (result error) {
	refuse := func() error {
		return retainInventoryFailure("admit", "acknowledgement", "identity", errRetainIdentity)
	}
	if status != 0 || request.Original.RunnerClosure != "closed" || facts.finalizer != 0 || facts.closure != "closed" {
		return refuse()
	}
	for i, value := range request.Grant[7:11] {
		if value != strconv.FormatUint(facts.work[i], 10) {
			return refuse()
		}
	}
	for _, holder := range facts.holders {
		if holder.state != "unused" && holder.state != "closed" {
			return retainInventoryFailure("admit", "holders", "identity", errRetainIdentity)
		}
	}
	cwd, err := os.Getwd()
	if err != nil {
		return retainLeaf(retainOpenLeaf(err), err)
	}
	public := filepath.Join(cwd, "docs", "spikes", "diagnostics", held.owner.launch.run)
	relative, err := filepath.Rel(held.owner.roots[3], public)
	if err != nil || filepath.IsAbs(relative) || relative == ".." || strings.HasPrefix(relative, "../") {
		return refuse()
	}
	if _, err := budget.remaining(true); err != nil {
		return err
	}
	fd, err := held.descriptor(4)
	if err != nil {
		return retainLeaf(retainOpenLeaf(err), err)
	}
	file, err := retainOpenAt(fd, relative, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0, held.ops)
	if err != nil {
		return retainLeaf(retainOpenLeaf(err), err)
	}
	store, err := held.retainStoreOpened(public, file)
	if err != nil {
		return retainLeaf(retainOpenLeaf(err), err)
	}
	defer func() {
		result = errors.Join(result, store.close())
		_, err := budget.remaining(true)
		result = errors.Join(result, err)
	}()
	identity, err := store.identity()
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	expected, err := retainContext(held.owner.context, held.owner.launch)
	if err != nil || identity != expected {
		return refuse()
	}
	terminal, _, err := store.terminal()
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	journal, err := store.walkEvents(nil)
	if err != nil {
		return retainLeaf(retainRootLeaf(err), err)
	}
	if terminal.Generation != facts.generation || terminal.State == "in_flight" ||
		terminal.WorkState != "private_retained" || journal.incomplete || journal.count != terminal.EventCount {
		return refuse()
	}
	_, err = budget.remaining(true)
	return err
}

func retainPurge(args []string, stdin io.Reader, stderr io.Writer, ops retainOps, expected retainExpectedPublication) int {
	if len(args) != 3 {
		_ = reportRetainFailure(stderr, retainLeaf("BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", errRetainIdentity)) // the exit status is the report
		return 1
	}
	budget, err := newRetainBudget(args[0], args[1], clockGettime)
	if err != nil {
		_ = reportRetainFailure(stderr, retainLeaf("BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", err)) // the exit status is the report
		return 1
	}
	held := &retainHeldInput{ops: ops, stdin: stdin, stderr: stderr}
	held.owner, err = parseRetainOwnerInput([]byte(args[2]))
	if err != nil {
		return held.finish(retainSettled, budget, retainLeaf(
			"BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", err))
	}
	if held.owner.expected != expected {
		return held.finish(retainSettled, budget, retainLeaf(
			"BD-AUTHORITY:prepare:context:validate:actual_binding:identity", errRetainIdentity))
	}
	data, disposition, err := held.readInput(16384, budget)
	if err != nil || disposition != retainSettled {
		return held.finish(disposition, budget, retainLeaf(
			"BD-AUTHORITY:purge:grant:read:bounded_record:read", err))
	}
	request, status, err := decodeRetainPurge(data)
	if err != nil {
		return held.finish(retainSettled, budget, retainLeaf(
			"BD-AUTHORITY:purge:grant:validate:canonical:shape", err))
	}
	owner := held.owner
	launch, grant := owner.launch, request.Grant
	if launch.purpose != "acquire" || request.Launch != launch.raw || grant[0] == launch.attempt ||
		grant[0] == launch.origin || grant[1] != "purge-synthetic-work" || grant[2] != launch.run ||
		grant[3] != launch.attempt || grant[4] != launch.epoch || grant[5] != launch.role ||
		grant[6] != launch.slot || grant[11] != launch.manifest {
		return held.finish(retainSettled, budget, retainInventoryFailure("admit", "authority", "identity", errRetainIdentity))
	}
	disposition, err = constructRetainInput(held, budget)
	if err != nil || disposition != retainSettled {
		return held.finish(disposition, budget, err)
	}
	disposition, observed := held.perform(retainObservation, budget, true, func() retainActionResult {
		facts, err := retainCustody([]byte(request.Original.Custody), owner)
		if errors.Is(err, errRetainCustodyBinding) {
			return retainActionResult{err: retainInventoryFailure("admit", "acknowledgement", "identity", err)}
		}
		if err != nil {
			return retainActionResult{err: retainLeaf("BD-AUTHORITY:purge:grant:validate:canonical:shape", err)}
		}
		if err := retainPurgeAcknowledgement(held, request, facts, status, budget); err != nil {
			return retainActionResult{err: err}
		}
		held.parent, held.work, err = retainWorkRoot(held, budget)
		if err != nil {
			return retainActionResult{err: err}
		}
		var actual syscall.Stat_t
		stat := ops.fstat
		if stat == nil {
			stat = syscall.Fstat
		}
		workFD, err := retainFileFD(held.work)
		if err == nil {
			err = stat(workFD, &actual)
		}
		if err != nil {
			return retainActionResult{err: retainInventoryFailure("fstat", "metadata", "read", err)}
		}
		domain := held.domains[int(launch.role[1]-'1')+4]
		if grant[7] != domain.root[0] || grant[8] != domain.root[1] || grant[9] != domain.root[2] ||
			grant[10] != strconv.FormatUint(actual.Ino, 10) {
			return retainActionResult{err: retainInventoryFailure("admit", "authority", "identity", errRetainIdentity)}
		}
		entries, err := retainInventoryPass(held.work, launch.raw, budget, nil, false, ops)
		if err != nil {
			return retainActionResult{err: err}
		}
		if _, err := retainInventoryPass(held.work, launch.raw, budget, entries, true, ops); err != nil {
			return retainActionResult{err: err}
		}
		digest, err := retainInventoryDigest(launch.raw, entries)
		if err != nil {
			return retainActionResult{err: err}
		}
		if digest != grant[12] {
			return retainActionResult{err: retainInventoryFailure("admit", "authority", "identity", errRetainIdentity)}
		}
		return retainActionResult{err: retainDeleteInventory(held.parent, held.work, entries, budget, ops)}
	})
	return held.finish(disposition, budget, observed.err)
}

func retainInventory(args []string, stdin io.Reader, stdout, stderr io.Writer, ops retainOps, expected retainExpectedPublication) int {
	if len(args) != 3 {
		_ = reportRetainFailure(stderr, retainLeaf("BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", errRetainIdentity)) // the exit status is the report
		return 1
	}
	budget, err := newRetainBudget(args[0], args[1], clockGettime)
	if err != nil {
		_ = reportRetainFailure(stderr, retainLeaf("BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", err)) // the exit status is the report
		return 1
	}
	held := &retainHeldInput{ops: ops, stdin: stdin, stdout: stdout, stderr: stderr}
	held.owner, err = parseRetainOwnerInput([]byte(args[2]))
	if err != nil {
		return held.finish(retainSettled, budget, retainLeaf(
			"BD-AUTHORITY:prepare:owner_input:validate:canonical:shape", err))
	}
	if held.owner.expected != expected {
		return held.finish(retainSettled, budget, retainLeaf(
			"BD-AUTHORITY:prepare:context:validate:actual_binding:identity", errRetainIdentity))
	}
	if held.owner.launch.purpose != "acquire" {
		return held.finish(retainSettled, budget, retainInventoryFailure("admit", "authority", "identity", errRetainIdentity))
	}
	data, disposition, err := held.readInput(1, budget)
	if err != nil || disposition != retainSettled {
		return held.finish(disposition, budget, retainLeaf("BD-PURGE:purge:inventory:read:empty_stdin:read", err))
	}
	if len(data) != 0 {
		return held.finish(retainSettled, budget, retainLeaf(
			"BD-PURGE:purge:inventory:validate:empty_stdin:shape", errRetainIdentity))
	}
	disposition, err = constructRetainInput(held, budget)
	if err != nil || disposition != retainSettled {
		return held.finish(disposition, budget, err)
	}
	disposition, observed := held.perform(retainObservation, budget, true, func() retainActionResult {
		var err error
		held.parent, held.work, err = retainWorkRoot(held, budget)
		if err != nil {
			return retainActionResult{err: err}
		}
		entries, err := retainInventoryPass(held.work, held.owner.launch.raw, budget, nil, false, ops)
		if err != nil {
			return retainActionResult{err: err}
		}
		if _, err := retainInventoryPass(held.work, held.owner.launch.raw, budget, entries, true, ops); err != nil {
			return retainActionResult{err: err}
		}
		digest, err := retainInventoryDigest(held.owner.launch.raw, entries)
		return retainActionResult{data: []byte(digest), err: err}
	})
	if observed.err != nil || disposition != retainSettled {
		return held.finish(disposition, budget, observed.err)
	}
	disposition, err = held.release(budget)
	if err != nil || disposition != retainSettled {
		return held.finish(disposition, budget, err)
	}
	disposition, output := held.perform(retainOutput, budget, true, func() retainActionResult {
		return retainActionResult{err: retainCheckedOutput(held, budget, stdout, observed.data,
			"BD-PURGE:purge:inventory:write:digest:write", "BD-PURGE:purge:inventory:close:digest:status")}
	})
	return held.finish(disposition, budget, output.err)
}

type retainInventoryEntry struct {
	path string
	stat syscall.Stat_t
}

func retainInventoryFailure(emitter, predicate, check string, err error) error {
	return retainLeaf("BD-PURGE:purge:work:"+emitter+":"+predicate+":"+check, err)
}

func retainInventoryMetadata(st syscall.Stat_t) (syscall.Stat_t, error) {
	kind := st.Mode & syscall.S_IFMT
	if (kind != syscall.S_IFDIR && kind != syscall.S_IFREG) || st.Uid != 1000 || st.Gid != 1000 ||
		st.Nlink == 0 || kind == syscall.S_IFREG && st.Nlink != 1 || st.Mode&0077 != 0 || st.Mode&07000 != 0 {
		return syscall.Stat_t{}, retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
	}
	if st.Size < 0 || st.Mtim.Nsec < 0 || st.Mtim.Nsec > 999999999 || st.Ctim.Nsec < 0 || st.Ctim.Nsec > 999999999 {
		return syscall.Stat_t{}, retainInventoryFailure("validate", "inventory", "bounds", errRetainCap)
	}
	return syscall.Stat_t{Dev: st.Dev, Ino: st.Ino, Mode: st.Mode, Uid: st.Uid, Gid: st.Gid,
		Nlink: st.Nlink, Size: st.Size, Mtim: st.Mtim, Ctim: st.Ctim}, nil
}

func retainInventoryStat(f *os.File, mount uint64, ops retainOps) (syscall.Stat_t, error) {
	fd, err := retainFileFD(f)
	if err != nil {
		return syscall.Stat_t{}, retainInventoryFailure("fstat", "metadata", "read", err)
	}
	stat := ops.fstat
	if stat == nil {
		stat = syscall.Fstat
	}
	var st syscall.Stat_t
	if err := stat(fd, &st); err != nil {
		return st, retainInventoryFailure("fstat", "metadata", "read", err)
	}
	st, err = retainInventoryMetadata(st)
	if err != nil {
		return st, err
	}
	mountID := ops.mountID
	if mountID == nil {
		mountID = retainMountIDFD
	}
	id, err := mountID(fd, false)
	if err != nil {
		return st, retainInventoryFailure("fstat", "metadata", "read", err)
	}
	if id != mount {
		return st, retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
	}
	return st, nil
}

func retainInventoryClose(file *os.File, ops retainOps) error {
	return retainInventoryFailure("close", "walk_handle", "status", ops.release(file))
}

func retainInventoryPath(path string) bool {
	if len(path) > 4096 || strings.IndexByte(path, 0) >= 0 {
		return false
	}
	if path == "" {
		return true
	}
	for depth := 1; ; depth++ {
		part, rest, more := strings.Cut(path, "/")
		if depth > 64 || part == "" || part == "." || part == ".." {
			return false
		}
		if !more {
			return true
		}
		path = rest
	}
}

const retainPathOnly = 0x200000

func retainWalkOpen(root *os.File, path string, ops retainOps) (*os.File, error) {
	if !retainInventoryPath(path) {
		return nil, retainInventoryFailure("validate", "inventory", "bounds", errRetainCap)
	}
	mount, err := retainMountID(root, false)
	if err != nil {
		return nil, retainInventoryFailure("fstat", "metadata", "read", err)
	}
	fd, err := syscall.Openat(int(root.Fd()), ".", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, retainInventoryFailure("open", "rooted_object", "status", err)
	}
	current := os.NewFile(uintptr(fd), "work")
	for {
		if _, err := retainInventoryStat(current, mount, ops); err != nil {
			return nil, errors.Join(err, retainInventoryClose(current, ops))
		}
		if path == "" {
			return current, nil
		}
		part, rest, more := strings.Cut(path, "/")
		flags := syscall.O_RDONLY | syscall.O_DIRECTORY | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
		if !more {
			// Probe kind without invoking a device or FIFO open operation.
			flags = retainPathOnly | syscall.O_NOFOLLOW | syscall.O_CLOEXEC
		}
		next, openErr := syscall.Openat(int(current.Fd()), part, flags, 0)
		closeErr := retainInventoryClose(current, ops)
		if openErr != nil {
			return nil, errors.Join(retainInventoryFailure("open", "rooted_object", "status", openErr), closeErr)
		}
		current = os.NewFile(uintptr(next), part)
		if closeErr != nil {
			return nil, errors.Join(closeErr, retainInventoryClose(current, ops))
		}
		if !more {
			original, err := retainInventoryStat(current, mount, ops)
			if err != nil {
				return nil, errors.Join(err, retainInventoryClose(current, ops))
			}
			if original.Mode&syscall.S_IFMT != syscall.S_IFDIR {
				return current, nil
			}
			fd, openErr := syscall.Openat(int(current.Fd()), ".", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
			if openErr != nil {
				return nil, errors.Join(retainInventoryFailure("open", "rooted_object", "status", openErr),
					retainInventoryClose(current, ops))
			}
			directory := os.NewFile(uintptr(fd), part)
			actual, statErr := retainInventoryStat(directory, mount, ops)
			if statErr == nil && actual != original {
				statErr = retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
			}
			closeErr := retainInventoryClose(current, ops)
			if statErr != nil || closeErr != nil {
				return nil, errors.Join(statErr, closeErr, retainInventoryClose(directory, ops))
			}
			return directory, nil
		}
		path = rest
	}
}

func retainInventoryPass(root *os.File, launch string, budget *retainBudget, entries []retainInventoryEntry,
	verify bool, ops retainOps) ([]retainInventoryEntry, error) {
	if _, err := parseRetainLaunch(launch); err != nil {
		return nil, retainInventoryFailure("validate", "inventory", "bounds", err)
	}
	mount, err := retainMountID(root, false)
	if err != nil {
		return nil, retainInventoryFailure("fstat", "metadata", "read", err)
	}
	rootStat, err := retainInventoryStat(root, mount, ops)
	if err != nil {
		return nil, err
	}
	bytesLeft := 1048576 - 43 - len(launch) - 81
	if bytesLeft < 0 || len(entries) > 4096 {
		return nil, retainInventoryFailure("validate", "inventory", "bounds", errRetainCap)
	}
	if !verify {
		entries = make([]retainInventoryEntry, 1, 4096)
		entries[0] = retainInventoryEntry{"", rootStat}
	} else if len(entries) == 0 || entries[0].path != "" || entries[0].stat != rootStat {
		return nil, retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
	}
	var seen [4096]bool
	seen[0] = true
	count, decoded := 1, 0
	inodes := map[[2]uint64]bool{{uint64(rootStat.Dev), rootStat.Ino}: true}
	dirent := ops.dirent
	if dirent == nil {
		dirent = syscall.ReadDirent
	}
	for index := 0; index < len(entries); index++ {
		if entries[index].stat.Mode&syscall.S_IFMT != syscall.S_IFDIR {
			continue
		}
		if _, err := budget.remaining(true); err != nil {
			return nil, err
		}
		dir, err := retainWalkOpen(root, entries[index].path, ops)
		if err != nil {
			return nil, err
		}
		var buffer [4096]byte
		dots := [2]bool{}
		var walkErr error
		for walkErr == nil {
			if _, walkErr = budget.remaining(true); walkErr != nil {
				break
			}
			n, err := dirent(int(dir.Fd()), buffer[:])
			if err != nil || n < 0 || n > len(buffer) {
				if err == nil {
					err = errRetainIdentity
				}
				walkErr = retainInventoryFailure("enumerate", "bounded_tree", "read", err)
				break
			}
			if n == 0 {
				break
			}
			for offset := 0; offset < n; {
				if n-offset < 20 {
					walkErr = retainInventoryFailure("enumerate", "bounded_tree", "read", errRetainIdentity)
					break
				}
				length := int(binary.LittleEndian.Uint16(buffer[offset+16 : offset+18]))
				if length < 20 || length > n-offset {
					walkErr = retainInventoryFailure("enumerate", "bounded_tree", "read", errRetainIdentity)
					break
				}
				names := buffer[offset+19 : offset+length]
				end := bytes.IndexByte(names, 0)
				offset += length
				decoded++
				if end < 1 || decoded > 4096+2*4096+1 {
					walkErr = retainInventoryFailure("validate", "inventory", "bounds", errRetainCap)
					break
				}
				rawName := names[:end]
				if bytes.Equal(rawName, []byte(".")) || bytes.Equal(rawName, []byte("..")) {
					at := end - 1
					if dots[at] {
						walkErr = retainInventoryFailure("enumerate", "bounded_tree", "read", errRetainIdentity)
						break
					}
					dots[at] = true
					continue
				}
				prefix := entries[index].path
				pathLength := end
				if prefix != "" {
					pathLength += len(prefix) + 1
				}
				if bytes.IndexByte(rawName, '/') >= 0 || pathLength > 4096 ||
					prefix != "" && strings.Count(prefix, "/")+2 > 64 ||
					count == 4096 || pathLength > bytesLeft-81 {
					walkErr = retainInventoryFailure("validate", "inventory", "bounds", errRetainCap)
					break
				}
				path := string(rawName)
				if prefix != "" {
					path = prefix + "/" + string(rawName)
				}
				count++
				bytesLeft -= 81 + pathLength
				if _, walkErr = budget.remaining(true); walkErr != nil {
					break
				}
				child, err := retainWalkOpen(root, path, ops)
				if err != nil {
					walkErr = err
					break
				}
				st, statErr := retainInventoryStat(child, mount, ops)
				closeErr := retainInventoryClose(child, ops)
				if statErr != nil || closeErr != nil {
					walkErr = errors.Join(statErr, closeErr)
					break
				}
				key := [2]uint64{uint64(st.Dev), st.Ino}
				if inodes[key] {
					walkErr = retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
					break
				}
				inodes[key] = true
				if verify {
					at := sort.Search(len(entries), func(i int) bool { return entries[i].path >= path })
					if at == len(entries) || entries[at].path != path || seen[at] || entries[at].stat != st {
						walkErr = retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
						break
					}
					seen[at] = true
				} else {
					entries = append(entries, retainInventoryEntry{path, st})
				}
			}
		}
		actual, statErr := retainInventoryStat(dir, mount, ops)
		if statErr == nil && actual != entries[index].stat {
			statErr = retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
		}
		closeErr := retainInventoryClose(dir, ops)
		if err := errors.Join(walkErr, statErr, closeErr); err != nil {
			return nil, err
		}
	}
	if verify {
		for i := range entries {
			if !seen[i] {
				return nil, retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
			}
		}
	} else {
		sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })
	}
	if _, err := budget.remaining(true); err != nil {
		return nil, err
	}
	return entries, nil
}

func retainInventoryDigest(launch string, entries []retainInventoryEntry) (string, error) {
	if _, err := parseRetainLaunch(launch); err != nil || len(entries) == 0 || len(entries) > 4096 {
		return "", retainInventoryFailure("validate", "inventory", "bounds", errRetainIdentity)
	}
	left := 1048576 - 43 - len(launch)
	for i, entry := range entries {
		if !retainInventoryPath(entry.path) || i == 0 && (entry.path != "" || entry.stat.Mode&syscall.S_IFMT != syscall.S_IFDIR) ||
			i > 0 && entries[i-1].path >= entry.path || len(entry.path) > left-81 {
			return "", retainInventoryFailure("validate", "inventory", "bounds", errRetainCap)
		}
		if _, err := retainInventoryMetadata(entry.stat); err != nil {
			return "", err
		}
		left -= 81 + len(entry.path)
	}
	h := sha256.New()
	h.Write([]byte("Boxset synthetic-work inventory v1\x00"))
	var word [8]byte
	u32 := func(v uint32) { binary.BigEndian.PutUint32(word[:4], v); h.Write(word[:4]) }
	u64 := func(v uint64) { binary.BigEndian.PutUint64(word[:], v); h.Write(word[:]) }
	u32(uint32(len(launch)))
	h.Write([]byte(launch))
	u32(uint32(len(entries)))
	for _, entry := range entries {
		st := entry.stat
		u32(uint32(len(entry.path)))
		h.Write([]byte(entry.path))
		kind := byte(1)
		if st.Mode&syscall.S_IFMT == syscall.S_IFDIR {
			kind = 0
		}
		h.Write([]byte{kind})
		major, minor := retainDevice(uint64(st.Dev))
		for _, value := range []uint64{major, minor, st.Ino} {
			u64(value)
		}
		for _, value := range []uint32{st.Mode, st.Uid, st.Gid} {
			u32(value)
		}
		for _, value := range []uint64{uint64(st.Nlink), uint64(st.Size), uint64(st.Mtim.Sec)} {
			u64(value)
		}
		u32(uint32(st.Mtim.Nsec))
		u64(uint64(st.Ctim.Sec))
		u32(uint32(st.Ctim.Nsec))
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

func retainWorkRoot(h *retainHeldInput, budget *retainBudget) (*os.File, *os.File, error) {
	if h.owner.launch.purpose != "acquire" || len(h.owner.launch.role) != 2 ||
		h.owner.launch.role[0] != 'W' || h.owner.launch.role[1] < '1' || h.owner.launch.role[1] > '7' {
		return nil, nil, retainInventoryFailure("admit", "authority", "identity", errRetainIdentity)
	}
	if _, err := budget.remaining(true); err != nil {
		return nil, nil, err
	}
	wi := int(h.owner.launch.role[1]-'1') + 5
	domainFD, err := retainFileFD(h.files[wi])
	if err != nil {
		return nil, nil, retainInventoryFailure("fstat", "metadata", "read", err)
	}
	if err := syscall.Flock(domainFD, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, nil, retainInventoryFailure("lock", "lifecycle", "status", err)
	}
	if _, err := budget.remaining(true); err != nil {
		return nil, nil, err
	}
	parentFD, err := syscall.Openat(domainFD, h.owner.launch.run,
		syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, retainInventoryFailure("open", "rooted_object", "status", err)
	}
	parent := os.NewFile(uintptr(parentFD), "run")
	var work *os.File
	fail := func(primary error) (*os.File, *os.File, error) {
		if work != nil {
			primary = errors.Join(primary, retainInventoryFailure("close", "root_handle", "status", h.ops.release(work)))
		}
		return nil, nil, errors.Join(primary,
			retainInventoryFailure("close", "parent_handle", "status", h.ops.release(parent)))
	}
	if _, err := budget.remaining(true); err != nil {
		return fail(err)
	}
	workFD, err := syscall.Openat(parentFD, "work", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return fail(retainInventoryFailure("open", "rooted_object", "status", err))
	}
	work = os.NewFile(uintptr(workFD), "work")
	stat, mountID := h.ops.fstat, h.ops.mountID
	if stat == nil {
		stat = syscall.Fstat
	}
	if mountID == nil {
		mountID = retainMountIDFD
	}
	var pstat, wstat, dstat syscall.Stat_t
	for _, source := range [...]struct {
		fd   int
		stat *syscall.Stat_t
	}{{parentFD, &pstat}, {workFD, &wstat}, {domainFD, &dstat}} {
		if _, err := budget.remaining(true); err != nil {
			return fail(err)
		}
		if err := stat(source.fd, source.stat); err != nil {
			return fail(retainInventoryFailure("fstat", "metadata", "read", err))
		}
	}
	if pstat.Dev != dstat.Dev || wstat.Dev != dstat.Dev || pstat.Uid != dstat.Uid || pstat.Gid != dstat.Gid ||
		pstat.Mode&syscall.S_IFMT != syscall.S_IFDIR || wstat.Mode&syscall.S_IFMT != syscall.S_IFDIR ||
		pstat.Mode&07777 != 0700 || wstat.Mode&07777 != 0700 || wstat.Uid != 1000 || wstat.Gid != 1000 {
		return fail(retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity))
	}
	if _, err := budget.remaining(true); err != nil {
		return fail(err)
	}
	domainMount, err := mountID(domainFD, false)
	if err != nil {
		return fail(retainInventoryFailure("fstat", "metadata", "read", err))
	}
	for _, fd := range []int{parentFD, workFD} {
		if _, err := budget.remaining(true); err != nil {
			return fail(err)
		}
		mount, err := mountID(fd, false)
		if err != nil {
			return fail(retainInventoryFailure("fstat", "metadata", "read", err))
		}
		if mount != domainMount {
			return fail(retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity))
		}
	}
	if _, err := budget.remaining(true); err != nil {
		return fail(err)
	}
	if err := syscall.Flock(workFD, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fail(retainInventoryFailure("lock", "lifecycle", "status", err))
	}
	if _, err := budget.remaining(true); err != nil {
		return fail(err)
	}
	return parent, work, nil
}

func retainParentNamespace(parent *os.File, path string, entries []retainInventoryEntry, removed []bool,
	budget *retainBudget, ops retainOps) error {
	if len(entries) == 0 || len(entries) > 4096 || len(removed) != len(entries) || !retainInventoryPath(path) {
		return retainInventoryFailure("validate", "inventory", "bounds", errRetainCap)
	}
	var buffer [4096]byte
	if _, err := parent.Seek(0, io.SeekStart); err != nil {
		return retainInventoryFailure("enumerate", "bounded_tree", "read", err)
	}
	var seen [4096]bool
	dots := [2]bool{}
	decoded := 0
	dirent := ops.dirent
	if dirent == nil {
		dirent = syscall.ReadDirent
	}
	for {
		if _, err := budget.remaining(true); err != nil {
			return err
		}
		n, err := dirent(int(parent.Fd()), buffer[:])
		if err != nil {
			return retainInventoryFailure("enumerate", "bounded_tree", "read", err)
		}
		if n < 0 || n > len(buffer) {
			return retainInventoryFailure("enumerate", "bounded_tree", "read", errRetainIdentity)
		}
		if n == 0 {
			break
		}
		for offset := 0; offset < n; {
			if n-offset < 20 {
				return retainInventoryFailure("enumerate", "bounded_tree", "read", errRetainIdentity)
			}
			length := int(binary.LittleEndian.Uint16(buffer[offset+16 : offset+18]))
			if length < 20 || length > n-offset {
				return retainInventoryFailure("enumerate", "bounded_tree", "read", errRetainIdentity)
			}
			names := buffer[offset+19 : offset+length]
			end := bytes.IndexByte(names, 0)
			offset += length
			decoded++
			if end < 1 {
				return retainInventoryFailure("enumerate", "bounded_tree", "read", errRetainIdentity)
			}
			if decoded > 4096+2+1 {
				return retainInventoryFailure("validate", "inventory", "bounds", errRetainCap)
			}
			rawName := names[:end]
			if bytes.Equal(rawName, []byte(".")) || bytes.Equal(rawName, []byte("..")) {
				at := end - 1
				if dots[at] {
					return retainInventoryFailure("enumerate", "bounded_tree", "read", errRetainIdentity)
				}
				dots[at] = true
				continue
			}
			pathLength := end
			if path != "" {
				pathLength += len(path) + 1
			}
			if pathLength > 4096 || bytes.IndexByte(rawName, '/') >= 0 {
				return retainInventoryFailure("validate", "inventory", "bounds", errRetainCap)
			}
			full := string(rawName)
			if path != "" {
				full = path + "/" + string(rawName)
			}
			at := sort.Search(len(entries), func(i int) bool { return entries[i].path >= full })
			if at == len(entries) || entries[at].path != full || removed[at] || seen[at] {
				return retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
			}
			seen[at] = true
		}
	}
	for i, entry := range entries {
		if i == 0 || removed[i] {
			continue
		}
		dir := ""
		if slash := strings.LastIndexByte(entry.path, '/'); slash >= 0 {
			dir = entry.path[:slash]
		}
		if dir == path && !seen[i] {
			return retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
		}
	}
	return nil
}

func retainRemoveAt(parent *os.File, name string, directory bool) error {
	path, err := syscall.BytePtrFromString(name)
	if err != nil {
		return err
	}
	flags := uintptr(0)
	if directory {
		flags = 0x200
	}
	_, _, errno := syscall.Syscall(syscall.SYS_UNLINKAT, parent.Fd(), uintptr(unsafe.Pointer(path)), flags)
	if errno != 0 {
		return errno
	}
	return nil
}

func retainDeleteInventory(parent, work *os.File, entries []retainInventoryEntry, budget *retainBudget, ops retainOps) error {
	if len(entries) == 0 || len(entries) > 4096 {
		return retainInventoryFailure("validate", "inventory", "bounds", errRetainCap)
	}
	mount, err := retainMountID(work, false)
	if err != nil {
		return retainInventoryFailure("fstat", "metadata", "read", err)
	}
	syncDirectory := func(file *os.File) error {
		if _, err := budget.remaining(true); err != nil {
			return err
		}
		sync := ops.sync
		if sync == nil {
			sync = (*os.File).Sync
		}
		return retainInventoryFailure("sync", "directory", "sync", sync(file))
	}
	var removed [4096]bool
	residual := removed[:len(entries)]
	for i := len(entries) - 1; i > 0; i-- {
		if _, err := budget.remaining(true); err != nil {
			return err
		}
		entry := entries[i]
		dirPath, name := "", entry.path
		if slash := strings.LastIndexByte(entry.path, '/'); slash >= 0 {
			dirPath, name = entry.path[:slash], entry.path[slash+1:]
		}
		at := sort.Search(len(entries), func(i int) bool { return entries[i].path >= dirPath })
		if at == len(entries) || entries[at].path != dirPath {
			return retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
		}
		err := func() (result error) {
			dir, err := retainWalkOpen(work, dirPath, ops)
			if err != nil {
				return err
			}
			defer func() { result = errors.Join(result, retainInventoryClose(dir, ops)) }()
			st, err := retainInventoryStat(dir, mount, ops)
			if err != nil {
				return err
			}
			if st != entries[at].stat {
				return retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
			}
			if err := retainParentNamespace(dir, dirPath, entries, residual, budget, ops); err != nil {
				return err
			}
			child, err := retainWalkOpen(work, entry.path, ops)
			if err != nil {
				return err
			}
			actual, childErr := retainInventoryStat(child, mount, ops)
			if childErr == nil && actual != entry.stat {
				childErr = retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
			}
			directory := actual.Mode&syscall.S_IFMT == syscall.S_IFDIR
			if childErr == nil && directory {
				childErr = retainParentNamespace(child, entry.path, entries, residual, budget, ops)
				if childErr == nil {
					childErr = syncDirectory(child)
				}
			}
			closeErr := retainInventoryClose(child, ops)
			if childErr != nil || closeErr != nil {
				return errors.Join(childErr, closeErr)
			}
			if _, err := budget.remaining(true); err != nil {
				return err
			}
			if err := retainRemoveAt(dir, name, directory); err != nil {
				return retainInventoryFailure("unlink", "owned_entry", "status", err)
			}
			residual[i] = true
			next, err := retainInventoryStat(dir, mount, ops)
			if err != nil {
				return err
			}
			links := st.Nlink
			if directory {
				links--
			}
			if next.Dev != st.Dev || next.Ino != st.Ino || next.Mode != st.Mode ||
				next.Uid != st.Uid || next.Gid != st.Gid || next.Nlink != links {
				return retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
			}
			entries[at].stat = next
			if err := retainParentNamespace(dir, dirPath, entries, residual, budget, ops); err != nil {
				return err
			}
			return syncDirectory(dir)
		}()
		if err != nil {
			return err
		}
	}
	if err := retainParentNamespace(work, "", entries, residual, budget, ops); err != nil {
		return err
	}
	if err := syncDirectory(work); err != nil {
		return err
	}
	held, err := retainInventoryStat(work, mount, ops)
	if err != nil {
		return err
	}
	if held != entries[0].stat {
		return retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
	}
	namedFD, err := syscall.Openat(int(parent.Fd()), "work", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return retainInventoryFailure("open", "rooted_object", "status", err)
	}
	named := os.NewFile(uintptr(namedFD), "work")
	namedStat, statErr := retainInventoryStat(named, mount, ops)
	if statErr == nil && namedStat != held {
		statErr = retainInventoryFailure("validate", "ownership", "identity", errRetainIdentity)
	}
	closeErr := retainInventoryClose(named, ops)
	if statErr != nil || closeErr != nil {
		return errors.Join(statErr, closeErr)
	}
	if _, err := budget.remaining(true); err != nil {
		return err
	}
	if err := retainRemoveAt(parent, "work", true); err != nil {
		return retainInventoryFailure("unlink", "owned_entry", "status", err)
	}
	if err := syncDirectory(parent); err != nil {
		return err
	}
	fd, err := syscall.Openat(int(parent.Fd()), "work", syscall.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err == nil {
		unexpected := os.NewFile(uintptr(fd), "unexpected_work")
		return errors.Join(retainInventoryFailure("verify", "absence", "identity", errRetainIdentity),
			retainInventoryClose(unexpected, ops))
	}
	if !errors.Is(err, syscall.ENOENT) {
		return retainInventoryFailure("verify", "absence", "read", err)
	}
	_, err = budget.remaining(true)
	return err
}

type retainResultObservation interface {
	DiagnosticResult() (exit int, exitKnown bool, timedOut bool, timeoutKnown bool)
	DiagnosticBoundary() string
}

type retainSourceResult struct {
	Schema         int64  `json:"schema"`
	Representation string `json:"representation"`
	AttemptID      string `json:"attempt_id"`
	Exit           int64  `json:"exit"`
	ExitKnown      bool   `json:"exit_known"`
	TimedOut       bool   `json:"timed_out"`
	TimeoutKnown   bool   `json:"timeout_known"`
	Completion     string `json:"completion"`
}

func (view retainSourceResult) valid() error {
	if view.Schema != 1 || view.Representation != "inline" ||
		!validLowerHex(view.AttemptID, 32) || view.AttemptID == "00000000000000000000000000000000" ||
		view.Exit < -1 || view.Exit > 255 || view.Completion != "tree_quiescent" && view.Completion != "unknown" {
		return errRetainIdentity
	}
	return nil
}

// Invocation custody belongs to the checkpoint writer; a scalar view grants no authority.
func retainManagedResult(expected, completed [16]byte, completion string, original retainResultObservation,
	originalErr error) (*retainSourceResult, error) {
	if expected == ([16]byte{}) || expected != completed || original == nil {
		return nil, errRetainIdentity
	}
	exit, exitKnown, timedOut, timeoutKnown := original.DiagnosticResult()
	if originalErr != nil {
		var paired retainResultObservation
		if !errors.As(originalErr, &paired) {
			return nil, errRetainIdentity
		}
		pairedExit, pairedExitKnown, pairedTimedOut, pairedTimeoutKnown := paired.DiagnosticResult()
		if pairedExit != exit || pairedExitKnown != exitKnown || pairedTimedOut != timedOut ||
			pairedTimeoutKnown != timeoutKnown || paired.DiagnosticBoundary() != original.DiagnosticBoundary() {
			return nil, errRetainIdentity
		}
	}
	view := &retainSourceResult{Schema: 1, Representation: "inline", AttemptID: fmt.Sprintf("%x", completed),
		Exit: int64(exit), ExitKnown: exitKnown, TimedOut: timedOut, TimeoutKnown: timeoutKnown, Completion: completion}
	if err := view.valid(); err != nil {
		return nil, err
	}
	if len(encodeJSON(view)) > retainMaxSourceResult {
		return nil, errRetainCap
	}
	return view, nil
}

func decodeRetainCanonical(data []byte, value any) error {
	if !utf8.Valid(data) {
		return errRetainIdentity
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	decoder.UseNumber()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if !bytes.Equal(encodeJSON(value), data) {
		return errRetainIdentity
	}
	return nil
}

func decodeRetainSourceResult(data []byte) (*retainSourceResult, error) {
	if len(data) > retainMaxSourceResult {
		return nil, errRetainCap
	}
	var view retainSourceResult
	if err := decodeRetainCanonical(data, &view); err != nil {
		return nil, err
	}
	if err := view.valid(); err != nil {
		return nil, err
	}
	return &view, nil
}

type retainWantedRelation struct {
	AuthorityRevision        string  `json:"authority_revision,omitempty"`
	CollectionRevision       string  `json:"collection_revision,omitempty"`
	CoverageRevision         string  `json:"coverage_revision,omitempty"`
	EpisodeID                string  `json:"episode_id,omitempty"`
	FileID                   string  `json:"file_id,omitempty"`
	Kind                     string  `json:"kind"`
	MappingRevision          string  `json:"mapping_revision,omitempty"`
	PartID                   string  `json:"part_id,omitempty"`
	ProjectionVersion        *uint32 `json:"projection_version,omitempty"`
	PublicationReceiptID     string  `json:"publication_receipt_id,omitempty"`
	PublicationReceiptSHA256 string  `json:"publication_receipt_sha256,omitempty"`
	QuerySHA256              string  `json:"query_sha256,omitempty"`
	QueryState               string  `json:"query_state,omitempty"`
	ResultSHA256             string  `json:"result_sha256,omitempty"`
	ResultState              string  `json:"result_state"`
	ScopeRevision            string  `json:"scope_revision,omitempty"`
	SelectedFileID           string  `json:"selected_file_id,omitempty"`
	SelectionID              string  `json:"selection_id,omitempty"`
	SelectionRevision        string  `json:"selection_revision,omitempty"`
	SlotID                   string  `json:"slot_id,omitempty"`
	TitleID                  string  `json:"title_id,omitempty"`
}

func consumeRetainID(field *string) bool {
	value, err := retainUnsigned(*field)
	if err != nil || value == 0 || value > 9223372036854775807 {
		return false
	}
	*field = ""
	return true
}

func consumeRetainDigest(field *string) bool {
	if !validLowerHex(*field, 64) {
		return false
	}
	*field = ""
	return true
}

func validateRetainWantedRelation(data []byte) error {
	if len(data) > retainMaxRecord {
		return errRetainCap
	}
	var relation retainWantedRelation
	if err := decodeRetainCanonical(data, &relation); err != nil {
		return err
	}
	retained := relation.ResultState == "retained"
	if relation.ResultState != "unavailable" && !retained {
		return errRetainIdentity
	}
	if retained && !consumeRetainDigest(&relation.ResultSHA256) {
		return errRetainIdentity
	}
	switch relation.Kind {
	case "acquisition":
	case "wanted_addressed":
		if retained || !consumeRetainID(&relation.TitleID) || !consumeRetainID(&relation.SlotID) {
			return errRetainIdentity
		}
		switch relation.QueryState {
		case "retained":
			if !consumeRetainDigest(&relation.QuerySHA256) {
				return errRetainIdentity
			}
		case "unavailable":
		default:
			return errRetainIdentity
		}
		relation.QueryState = ""
	case "wanted_snapshot":
		for _, field := range []*string{&relation.AuthorityRevision, &relation.CollectionRevision,
			&relation.CoverageRevision, &relation.MappingRevision, &relation.ScopeRevision,
			&relation.SlotID, &relation.TitleID} {
			if !consumeRetainID(field) {
				return errRetainIdentity
			}
		}
		if relation.ProjectionVersion == nil || *relation.ProjectionVersion == 0 ||
			!consumeRetainDigest(&relation.QuerySHA256) {
			return errRetainIdentity
		}
		relation.ProjectionVersion = nil
	case "coverage_link":
		for _, field := range []*string{&relation.EpisodeID, &relation.FileID, &relation.MappingRevision,
			&relation.PartID, &relation.PublicationReceiptID, &relation.SelectedFileID,
			&relation.SelectionID, &relation.SelectionRevision, &relation.SlotID, &relation.TitleID} {
			if !consumeRetainID(field) {
				return errRetainIdentity
			}
		}
		if !consumeRetainDigest(&relation.PublicationReceiptSHA256) {
			return errRetainIdentity
		}
	default:
		return errRetainIdentity
	}
	relation.Kind, relation.ResultState = "", ""
	if relation != (retainWantedRelation{}) {
		return errRetainIdentity
	}
	return nil
}

const retainWantedProtocol = "b54331361f743131a8da51da48a2e5a6d38362841715089f0edc7204340519c8"

var (
	errRetainSourceShape   = errors.New("source shape")
	errRetainSourceBinding = errors.New("source binding")
)

type retainFailure struct {
	BoundaryID string `json:"boundary_id"`
	Stage      string `json:"stage"`
	Resource   string `json:"resource"`
	Emitter    string `json:"emitter"`
	Predicate  string `json:"predicate"`
	Check      string `json:"check"`
	Reason     string `json:"reason"`
}

func (failure retainFailure) valid() error {
	for _, value := range [...]string{failure.BoundaryID, failure.Stage, failure.Resource,
		failure.Emitter, failure.Predicate, failure.Check} {
		if len(value) == 0 || len(value) > retainMaxName {
			return errRetainSourceShape
		}
		for i := range len(value) {
			if value[i] < 32 || value[i] > 126 {
				return errRetainSourceShape
			}
		}
	}
	if len(failure.Reason) == 0 || len(failure.Reason) > 64 {
		return errRetainSourceShape
	}
	leaf, known := lookupRetention(failure.BoundaryID)
	if !known || !strings.HasPrefix(failure.BoundaryID, "BC-") {
		return errRetainSourceShape
	}
	if failure.Stage != leaf.Stage || failure.Resource != leaf.Resource || failure.Emitter != leaf.Emitter ||
		failure.Predicate != leaf.Predicate || failure.Check != leaf.Check {
		return errRetainSourceBinding
	}
	return nil
}

type retainSourceRecord struct {
	Failure      retainFailure `json:"failure"`
	Family       string        `json:"family"`
	Outcome      string        `json:"outcome"`
	Status       string        `json:"status"`
	Observation  int64         `json:"observation"`
	Operation    int64         `json:"operation"`
	Completed    int64         `json:"completed"`
	OriginalExit exitValue     `json:"original_exit"`
	ProducerExit exitValue     `json:"producer_exit"`
	SinkExit     exitValue     `json:"sink_exit"`
}

func (source retainSourceRecord) valid() error {
	if err := source.Failure.valid(); err != nil {
		return err
	}
	if !retentionFamilies[source.Family] || !retentionOutcomes[source.Outcome] ||
		len(source.Status) == 0 || len(source.Status) > 64 ||
		source.Observation < 0 || source.Observation > retainMaxOperation ||
		source.Operation < 0 || source.Operation > retainMaxOperation ||
		source.Completed < 0 || source.Completed > retainMaxOperation {
		return errRetainSourceShape
	}
	for _, exit := range [...]exitValue{source.OriginalExit, source.ProducerExit, source.SinkExit} {
		if !exit.Unavailable && (exit.Value < 0 || exit.Value > 255) {
			return errRetainSourceShape
		}
	}
	return nil
}

func (source *retainSourceRecord) redact(environ []string) bool {
	reason, status := source.Failure.Reason, source.Status
	source.Failure.Reason = safeRetainReason(reason, environ)
	source.Status = safeRetainReason(status, environ)
	return source.Failure.Reason != reason || source.Status != status
}

type retainSourceOccurrence struct {
	SourceOrder  int64           `json:"source_order"`
	Source       json.RawMessage `json:"source"`
	Relation     json.RawMessage `json:"relation,omitempty"`
	SourceResult json.RawMessage `json:"source_result,omitempty"`
}

func decodeRetainSourceOccurrence(data []byte, identity retainIdentity, expected retainExpectedPublication) (retainSourceOccurrence, retainSourceRecord, error) {
	var occurrence retainSourceOccurrence
	var source retainSourceRecord
	if len(data) > expected.capacities().record {
		return occurrence, source, errRetainCap
	}
	if err := expected.matches(identity); err != nil {
		return occurrence, source, err
	}
	if decodeRetainCanonical(data, &occurrence) != nil || occurrence.SourceOrder < 1 ||
		occurrence.SourceOrder > int64(expected.capacities().events) || len(occurrence.Source)+1 > 2048 {
		return occurrence, source, errRetainSourceShape
	}
	if err := decodeRetainCanonical(occurrence.Source, &source); err != nil {
		return occurrence, source, errRetainSourceShape
	}
	if err := source.valid(); err != nil {
		return occurrence, source, err
	}
	if identity.Protocol == retainWantedProtocol {
		if validateRetainWantedRelation(occurrence.Relation) != nil {
			return occurrence, source, errRetainSourceShape
		}
	} else if len(occurrence.Relation) != 0 {
		return occurrence, source, errRetainSourceShape
	}
	if len(occurrence.SourceResult) != 0 {
		if _, err := decodeRetainSourceResult(occurrence.SourceResult); err != nil {
			return occurrence, source, errRetainSourceShape
		}
	}
	return occurrence, source, nil
}

func retainEventActionable(event retainEvent) bool {
	if event.Outcome == "failed" || event.Outcome == "interrupted" {
		return true
	}
	return len(event.OriginalSource) == 0 && event.Outcome == "unavailable" &&
		event.BoundaryID != "BD-CHILD-DIAG:diagnostic:child_envelope:docker_cp:transfer:status"
}

func (h *retainHeldInput) recordAction(work func() error) int {
	disposition, result := h.perform(retainObservation, h.budget, true, func() retainActionResult {
		return retainActionResult{err: work()}
	})
	return h.finish(disposition, h.budget, result.err)
}

func (h *retainHeldInput) recountRetention(dir string) (count int64, primary, stage string, result error) {
	s, err := h.openRetainStore(dir)
	if err != nil {
		return 0, "", "", retainLeaf(retainOpenLeaf(err), err)
	}
	defer func() { result = errors.Join(result, s.close()) }()
	if _, err := s.identity(); err != nil {
		return 0, "", "", retainLeaf(retainRootLeaf(err), err)
	}
	journal, err := s.walkEvents(nil)
	if err != nil {
		id := "BD-QRECOUNT:retention:events:read:bounded_prefix:read"
		if errors.Is(err, errRetainCap) {
			id = "BD-QRECOUNT:retention:events:validate:committed_bytes:bounds"
		} else if errors.Is(err, errRetainSourceShape) || errors.Is(err, errRetainSourceBinding) ||
			errors.Is(err, errRetainIdentity) {
			id = "BD-QRECOUNT:retention:events:validate:committed_prefix:shape"
		}
		return 0, "", "", retainLeaf(id, err)
	}
	primary = "none"
	if journal.primary != 0 {
		primary = strconv.FormatInt(journal.primary, 10)
	}
	return journal.count, primary, journal.stage, nil
}
