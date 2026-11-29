"""Update the authorized 8318 plugin with an immutable backup and rollback."""
import argparse
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import time
from urllib.error import HTTPError
from urllib.request import build_opener, ProxyHandler, Request
from host_8318_baseline import inspect_running_container, load_baseline, verify_package
from release_support import require_existing_plugin_identity

root = Path(__file__).resolve().parents[1]
data = Path.home()/'Library/Application Support/CLIProxyAPI/8.1.4-docker/data'
backups = Path.home()/'.local/share/cpa-quality-backups'
container_name = 'cpa-814-local-cpa-1'
asset_base = '/v0/resource/plugins/credential-ops/'
plugin = data/'plugins/credential-ops.so'
runtime = Path('plugin-data/credential-ops/login-runtime')
previous_plugin_sha256 = None
quality_db = Path('plugin-data/credential-ops/quality.db')
account_db = Path('plugin-data/credential-ops/accounts/credential-login.db')
private_paths = ()
opener=build_opener(ProxyHandler({}))
maintenance_window_seconds = 45

def tool(*args, **kwargs):
    return subprocess.run(args, stdout=subprocess.PIPE, stderr=subprocess.PIPE, check=True, timeout=50, **kwargs).stdout

def sha(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()

def require(ok, message):
    if not ok:
        raise ValueError(message)

def build_inspectors(directory):
    # Build all safeguards before stopping CPA; never reuse an untracked old binary.
    inputs = [root/'plugin/go.mod', root/'plugin/go.sum']
    sources = {name: root/'scripts'/('inspect_' + name + '.go')
               for name in ('background', 'upgrade_store', 'private_store')}
    inputs.extend(sources.values())
    before = {path.relative_to(root).as_posix(): sha(path) for path in inputs}
    binaries = {}
    for name, source in sources.items():
        binary = directory/('inspect-' + name.replace('_', '-'))
        tool('go', 'build', '-trimpath', '-o', str(binary), str(source), cwd=root/'plugin')
        binaries[name] = binary
    require(before == {path.relative_to(root).as_posix(): sha(path) for path in inputs},
            'inspection sources changed during build')
    evidence = {'source_sha256': before,
                'binary_sha256': {name: sha(binary) for name, binary in binaries.items()}}
    return binaries, evidence

def files(p):
    require(not p.is_symlink(), 'a protected path is a symbolic link')
    if p.is_file():
        return {'.':sha(p)}
    require(p.is_dir(), 'a protected directory is missing')
    out={}
    for item in sorted(p.rglob('*')):
        require(not item.is_symlink(), 'a protected path is a symbolic link')
        if item.is_file():
            out[item.relative_to(p).as_posix()]=sha(item)
    return out

def get(path, tag=None):
    req=Request('http://127.0.0.1:8318'+path,headers={'If-None-Match':tag} if tag else {})
    try:
        stream=opener.open(req,timeout=2)
    except HTTPError as exc:
        stream=exc
    with stream:
        return stream.status,stream.headers,stream.read()

def atomic_install(source, expected_digest):
    fd,tmp=tempfile.mkstemp(prefix='.credential-ops-updating-',dir=plugin.parent)
    temporary=Path(tmp)
    try:
        with os.fdopen(fd,'wb') as target, source.open('rb') as original:
            shutil.copyfileobj(original,target)
            target.flush()
            os.fsync(target.fileno())
        temporary.chmod(plugin.stat().st_mode & 0o777)
        require(sha(temporary)==expected_digest, 'staged plugin checksum mismatch')
        os.replace(temporary,plugin)
        directory=os.open(plugin.parent,os.O_RDONLY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    finally:
        temporary.unlink(missing_ok=True)

def preflight_report(directory, preflight):
    return json.loads(tool(str(preflight),str(directory/quality_db),str(directory/account_db)))

def stable_copy(source, target):
    for _ in range(4):
        before=sha(source)
        shutil.copyfile(source,target)
        target.chmod(0o600)
        if before==sha(target)==sha(source):
            return
    raise ValueError('could not read a stable private database snapshot')

def snapshot_background(scratch, preflight):
    for p in (quality_db,account_db):
        target=scratch/p
        target.parent.mkdir(parents=True,exist_ok=True,mode=0o700)
        stable_copy(data/p,target)
    return preflight_report(scratch, preflight)

def require_idle(report, allow_scheduled_maintenance=False):
    if not allow_scheduled_maintenance:
        require(report.get('no_pending_work_or_schedulable_rule_in_snapshot') is True,
                'the existing plugin has pending or scheduled work')
        return
    # Explicit maintenance permits quality timers only, never unfinished work or account automation.
    quality, account = report.get('quality'), report.get('account')
    require(isinstance(quality, dict) and isinstance(account, dict), 'incomplete maintenance preflight')
    blocked_counts = {
        'quality': ('pending_schedule_occurrences', 'queued_or_running_model_runs',
                    'accepted_or_running_rule_commands', 'pending_credential_writes',
                    'preparing_or_verifying_login_holds'),
        'account': ('account_relogin_permissions', 'nonterminal_jobs', 'jobs_with_unconfirmed_result',
                    'accepted_running_or_cancelling_batches', 'unconfirmed_conversion_receipts',
                    'pending_account_commands'),
    }
    for section, names in blocked_counts.items():
        for name in names:
            value = report[section].get(name)
            require(type(value) is int and value == 0,
                    'scheduled maintenance requires no pending work: ' + section + '.' + name)
    for name in ('inspection_enabled', 'global_relogin_enabled'):
        require(account.get(name) is False, 'scheduled maintenance does not allow account automation: ' + name)
    for name in ('rules', 'explicit_timer_permissions', 'enabled_scheduled_rules_without_hold',
                 'timers_with_persisted_permission'):
        value = quality.get(name)
        require(type(value) is int and value >= 0, 'incomplete maintenance preflight: quality.' + name)
    require('saved_global_scheduling_enabled' in quality and
            (quality['saved_global_scheduling_enabled'] is None or
             type(quality['saved_global_scheduling_enabled']) is bool), 'incomplete maintenance timer state')
    if quality['timers_with_persisted_permission']:
        require(type(quality.get('timers_without_next_run')) is int and quality['timers_without_next_run'] == 0,
                'scheduled maintenance requires a known next run for every active timer')
        raw = quality.get('next_scheduled_run_at')
        require(isinstance(raw, str), 'scheduled maintenance requires the next scheduled run time')
        try:
            due = datetime.fromisoformat(raw.replace('Z', '+00:00'))
            remaining = (due - datetime.now(timezone.utc)).total_seconds()
        except (TypeError, ValueError):
            raise ValueError('invalid next scheduled run time') from None
        require(remaining >= maintenance_window_seconds,
                'scheduled maintenance needs at least 45 seconds before the next run')

def verify_loaded(expected, host_version, old_assets=None):
    deadline=time.monotonic()+40
    while time.monotonic()<deadline:
        try:
            status,headers,body=get(asset_base+'index.html')
            if status==200 and hashlib.sha256(body).hexdigest()==expected['index.html']:
                break
        except (OSError,TimeoutError):
            pass
        time.sleep(.25)
    else:
        raise RuntimeError('the intended plugin index did not load on 8318')
    assets={}
    for name,digest in expected.items():
        status,headers,body=get(asset_base+name)
        etag=headers.get('ETag')
        require(status==200 and hashlib.sha256(body).hexdigest()==digest and etag,'served public resource mismatch')
        response,_,conditional=get(asset_base+name,etag)
        require(response==304 and not conditional,'unchanged resource did not revalidate')
        if old_assets and name in old_assets and old_assets[name]['sha256']!=digest:
            status,_,updated=get(asset_base+name,old_assets[name]['etag'])
            require(status==200 and hashlib.sha256(updated).hexdigest()==digest,'old resource ETag still matches changed content')
        assets[name]=digest
    require(get('/management.html')[0]==200,'CPA management panel unavailable')
    status,headers,_=get('/v0/management/plugins/credential-ops/targets')
    require(status==401 and headers.get('X-CPA-Version')==host_version,'unexpected CPA version or anonymous plugin status')
    return assets

def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('package', type=Path)
    parser.add_argument('output', type=Path)
    parser.add_argument('--allow-scheduled-maintenance', action='store_true',
                        help='permit explicitly approved maintenance with quality timers; still reject pending work and account automation')
    args = parser.parse_args(argv)
    package, output = args.package.resolve(), args.output.resolve()
    baseline = load_baseline()
    manifest = json.loads((package / 'build-manifest.json').read_text())
    os.umask(0o077)
    verify_package(manifest, baseline)
    current, image_id = inspect_running_container(baseline, container_name, lambda *parts: tool('docker', *parts))
    with tempfile.TemporaryDirectory(prefix='8318-inspectors-') as temporary:
        inspectors, evidence = build_inspectors(Path(temporary))
        deploy(package, output, args.allow_scheduled_maintenance, baseline, manifest,
               current, image_id, inspectors, evidence)

def deploy(package, output, allow_scheduled_maintenance, baseline, manifest,
           current, image_id, inspectors, inspector_evidence):
    global previous_plugin_sha256, private_paths
    preflight, comparison = inspectors['background'], inspectors['upgrade_store']
    require_existing_plugin_identity(plugin, data / 'plugin-data/credential-ops', manifest['platform'], manifest['arch'])
    require(json.loads(tool(str(preflight), '--verify-8318-config', str(data/'config.yaml')))['verified'], 'configured paths changed')
    require(not output.exists(), 'deployment report already exists')
    container=current['Id']
    require(current['HostConfig']['PortBindings']=={'8317/tcp':[{'HostIp':'127.0.0.1','HostPort':'8318'}]},'unexpected CPA port binding')
    matches=[m for m in current['Mounts'] if m['Destination']=='/data']
    require(len(matches)==1 and matches[0]['Type']=='bind' and matches[0]['RW'] and Path(matches[0]['Source']).resolve()==data.resolve() and not data.is_symlink(),'unexpected CPA data mount')
    require(len(current['Mounts']) == 1, 'a nested or additional mount prevents complete-volume backup')
    private_paths = tuple(sorted(p.name for p in data.iterdir()))
    require('inventory.json' not in private_paths, 'backup inventory name conflicts with an existing volume file')
    require(not backups.is_symlink() and backups.is_dir() and backups.stat().st_mode&0o077==0,'private backup parent missing')
    require(not plugin.is_symlink(), 'plugin must be a regular file')
    previous_plugin_sha256 = sha(plugin)
    candidate=package/'credential-ops.so'
    require(sha(candidate)==manifest['checksums']['credential-ops.so'],'candidate plugin checksum mismatch')
    old_assets={}
    for name in manifest['ui_source_sha256']:
        status,headers,body=get(asset_base+name)
        if status == 404:
            continue
        require(status==200 and headers.get('ETag'),'existing plugin asset could not be read')
        old_assets[name]={'sha256':hashlib.sha256(body).hexdigest(),'etag':headers['ETag']}
    with tempfile.TemporaryDirectory(prefix='8318-preflight-',dir=backups) as temporary:
        require_idle(snapshot_background(Path(temporary), preflight), allow_scheduled_maintenance)
    backup=Path(tempfile.mkdtemp(prefix='8318-before-'+manifest['plugin_version']+'-',dir=backups))
    deployed=False
    report={}
    try:
        tool('docker','stop','--time','12',container)
        require_existing_plugin_identity(plugin, data / 'plugin-data/credential-ops', manifest['platform'], manifest['arch'])
        snapshots={entry:files(data/entry) for entry in private_paths}
        for entry in private_paths:
            src,dst=data/entry,backup/entry
            if src.is_dir():
                shutil.copytree(src,dst)
            else:
                shutil.copy2(src,dst)
            require(files(dst)==snapshots[entry],'stopped-instance backup checksum mismatch')
        (backup/'inventory.json').write_text(json.dumps(snapshots,indent=2)+'\n')
        require(sha(backup/'plugins/credential-ops.so')==previous_plugin_sha256,'old plugin changed between preflight and cold backup')
        ready=preflight_report(backup, preflight)
        require_idle(ready, allow_scheduled_maintenance)
        atomic_install(candidate,manifest['checksums']['credential-ops.so'])
        deployed=True
        tool('docker','start',container)
        assets=verify_loaded(manifest['ui_source_sha256'],baseline['host_version'],old_assets)
        require(files(data/'config.yaml')==snapshots['config.yaml'],'CPA configuration changed during startup')
        verified_runtime=files(data/runtime)
        old_runtime=files(backup/runtime)
        require(all(verified_runtime.get(k)==v for k,v in old_runtime.items()),'existing runtime files changed during startup')
        added_runtime={k:v for k,v in verified_runtime.items() if k not in old_runtime}
        bundled=files(package/f'login-runtime-linux-{manifest["arch"]}')
        for k,v in added_runtime.items():
            require('/' in k and bundled.get(k.split('/',1)[1])==v, 'new runtime differs from verified package')
        comparisons={}
        with tempfile.TemporaryDirectory(prefix='8318-verify-',dir=backups) as temporary:
            temp=Path(temporary)
            engine=inspectors['private_store']
            for section in ('auth','plugin-data'):
                before,after=snapshots[section],files(data/section)
                changed=[path for path in sorted(set(after)|set(before)) if after.get(path)!=before.get(path)]
                runtime_prefix='credential-ops/login-runtime/'
                changed=[path for path in changed if not (section=='plugin-data' and path.startswith(runtime_prefix) and path[len(runtime_prefix):] in added_runtime)]
                require(all(path in before and path in after and path.endswith('.db') for path in changed),
                        'a protected non-database file changed during startup')
                for i,path in enumerate(changed):
                    old=temp/f'before-{i}.db'
                    new=temp/f'after-{i}.db'
                    stable_copy(backup/section/path,old)
                    stable_copy(data/section/path,new)
                    before_db=json.loads(tool(str(engine),str(old)))
                    after_db=json.loads(tool(str(engine),str(new)))
                    if before_db['sha256'] != after_db['sha256']:
                        require(section == 'plugin-data', 'a CPA credential database changed logically')
                        upgrade=json.loads(tool(str(comparison), str(old), str(new)))
                        require(upgrade['preserved'], 'plugin authority changed beyond approved migration')
                comparisons[section]={'files':len(before),'byte_identical':len(before)-len(changed),'verified_authority_bbolt':len(changed)}
        report={'host':'http://127.0.0.1:8318',**baseline,'image_id':image_id,
                'plugin_version':manifest['plugin_version'],'ui_version':manifest['ui_version'],
                'plugin_sha256':sha(plugin),'private_backup':str(backup),'asset_sha256':assets,
                'credential_contents_unchanged':True,'config_unchanged':True,'storage_preservation':comparisons,
                'existing_runtime_unchanged':True,'added_runtime_files':len(added_runtime),'runtime_version':manifest['runtime_version'],
                'embedded_login_runtime':True,'input_manifest_sha256':manifest['input_manifest_sha256'],
                'background_preflight':ready,'allow_scheduled_maintenance':allow_scheduled_maintenance,
                'inspection_tools':inspector_evidence,
                'anonymous_targets_status':401,'conditional_asset_revalidation':True}
        output.write_text(json.dumps(report,indent=2,ensure_ascii=False)+'\n')
    except BaseException:
        if deployed:
            tool('docker','stop','--time','12',container)
            atomic_install(backup/'plugins/credential-ops.so',previous_plugin_sha256)
        status=json.loads(tool('docker','inspect',container))[0]['State']
        if not status['Running']:
            tool('docker','start',container)
        if deployed:
            verify_loaded({name:row['sha256'] for name,row in old_assets.items()},baseline['host_version'])
        raise
    print(f'Deployed {manifest["plugin_version"]} / UI {manifest["ui_version"]} on 8318. Report: {output}')

if __name__=='__main__':
    main()
