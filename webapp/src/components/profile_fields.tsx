import React, {useEffect, useState} from 'react';
import {createPortal} from 'react-dom';
import {useSelector} from 'react-redux';
import type {GlobalState} from '@mattermost/types/store';

import {getPluginUrl} from '../base_url';
import {useServerConfig} from '../hooks';
import ErrorBoundary from './error_boundary';

type Field = {id: string; label: string; showOnCard: boolean};
type Schema = {revision: string; fields: Field[]};
type Entry = {id: string; label: string; value: string};

type ProfileProps = {pluginUrl: string};
type CardProps = {user?: {id: string; is_bot?: boolean}; fromWebhook?: boolean};

async function requestProfile<T>(pluginUrl: string, path: string, payload?: unknown, signal?: AbortSignal): Promise<T> {
    const response = await fetch(`${pluginUrl}/api/v1/profile/${path}`, {
        method: payload === undefined ? 'GET' : 'POST',
        credentials: 'same-origin',
        headers: {'Content-Type': 'application/json', 'X-Requested-With': 'XMLHttpRequest'},
        body: payload === undefined ? undefined : JSON.stringify(payload),
        signal,
    });
    if (!response.ok) {
        const detail = await response.text();
        throw new Error(response.status === 401 ? '请重新登录后再试。' : (detail.trim().slice(0, 200) || `请求失败（${response.status}）`));
    }
    return response.json();
}

function useProfileData<T>(pluginUrl: string, path: string, revision = 0) {
    const [result, setResult] = useState<{data?: T; error?: string}>({});
    useEffect(() => {
        const controller = new AbortController();
        setResult({});
        if (path) {
            requestProfile<T>(pluginUrl, path, undefined, controller.signal).then(
                (data) => {
                    if (!controller.signal.aborted) {
                        setResult({data});
                    }
                },
                (error: Error) => {
                    if (!controller.signal.aborted) {
                        setResult({error: error.message});
                    }
                },
            );
        }
        return () => controller.abort();
    }, [pluginUrl, path, revision]);
    return result;
}

export function ProfileFieldsAdmin() {
    const pluginUrl = useSelector(getPluginUrl);
    const [reload, setReload] = useState(0);
    const {data, error} = useProfileData<Schema>(pluginUrl, 'fields', reload);

    return (
        <div>
            {error && <p role='alert'>{error}</p>}
            {error && <button type='button' className='btn btn-default' onClick={() => setReload(reload + 1)}>{'重试'}</button>}
            {!data && !error && <p>{'正在载入字段…'}</p>}
            {data && <ProfileFieldsDraft key={data.revision} initial={data} pluginUrl={pluginUrl} reload={() => setReload(reload + 1)}/>}
        </div>
    );
}

function ProfileFieldsDraft({initial, pluginUrl, reload}: ProfileProps & {initial: Schema; reload: () => void}) {
    const [saved, setSaved] = useState(initial);
    const [fields, setFields] = useState(initial.fields);
    const [saving, setSaving] = useState(false);
    const [message, setMessage] = useState<{text: string; error?: boolean}>();
    const dirty = fields !== saved.fields;
    const hasRemovedField = saved.fields.some(({id}) => !fields.some((field) => field.id === id));

    function editField(index: number, changes: Partial<Field>) {
        setFields(fields.map((field, i) => i === index ? {...field, ...changes} : field));
        setMessage(undefined);
    }

    async function save() {
        if (hasRemovedField && !window.confirm('移除属性后，已有的用户值将不再显示。确定保存？')) {
            return;
        }
        setSaving(true);
        setMessage(undefined);
        try {
            const result = await requestProfile<Schema>(pluginUrl, 'fields', {revision: saved.revision, fields});
            setSaved(result);
            setFields(result.fields);
            setMessage({text: '个人资料属性已保存。'});
        } catch (error) {
            setMessage({text: (error as Error).message, error: true});
        } finally {
            setSaving(false);
        }
    }

    return (
        <div>
            <p>{'最多 20 个单行文本属性。用户在「账号设置 → 个人资料」填写自己的值，勾选的属性有值时才在资料卡展示。'}</p>
            {fields.map((field, index) => (
                <div key={field.id || `new-${index}`} style={{display: 'flex', flexWrap: 'wrap', gap: 8, alignItems: 'center', marginBottom: 8}}>
                    <input
                        aria-label={`属性 ${index + 1} 的名称`}
                        className='form-control'
                        style={{width: 230, maxWidth: '100%'}}
                        placeholder='例如：部门'
                        value={field.label}
                        disabled={saving}
                        onChange={(event) => editField(index, {label: event.target.value})}
                    />
                    <label style={{marginBottom: 0}}>
                        <input type='checkbox' checked={field.showOnCard} disabled={saving} onChange={(event) => editField(index, {showOnCard: event.target.checked})}/>
                        {' 在资料卡展示'}
                    </label>
                    <button type='button' className='btn btn-default' disabled={saving} aria-label={`移除属性 ${index + 1}`} onClick={() => {
                        setFields(fields.filter((_, i) => i !== index));
                        setMessage(undefined);
                    }}>{'移除'}</button>
                </div>
            ))}
            <div style={{display: 'flex', flexWrap: 'wrap', gap: 8}}>
                <button type='button' className='btn btn-default' disabled={saving || fields.length >= 20} onClick={() => {
                    setFields([...fields, {id: '', label: '', showOnCard: true}]);
                    setMessage(undefined);
                }}>{'新增属性'}</button>
                <button type='button' className='btn btn-primary' disabled={saving || !dirty} onClick={() => void save()}>{saving ? '保存中…' : '保存属性'}</button>
                <button type='button' className='btn btn-default' disabled={saving} onClick={() => {
                    if (!dirty || window.confirm('重新载入会丢弃未保存的修改。继续？')) {
                        reload();
                    }
                }}>{'重新载入'}</button>
            </div>
            {message && <p role={message.error ? 'alert' : 'status'} style={{marginTop: 8}}>{message.text}</p>}
        </div>
    );
}

export function ProfileFieldsController() {
    const pluginUrl = useSelector(getPluginUrl);
    const userId = useSelector((state: GlobalState) => state.entities.users.currentUserId);
    const profilePopoverWidth = useServerConfig()?.profilePopoverWidth;
    const [target, setTarget] = useState<Element | null>(null);
    useEffect(() => {
        // 10.12.4 has a profile card plugin hook, but no hook for this settings tab.
        let previous: Element | null = null;
        const syncTarget = () => {
            const next = document.getElementById('profileSettings')?.querySelector(':scope > .user-settings') ?? null;
            if (next !== previous) {
                previous = next;
                setTarget(next);
            }
        };
        const observer = new MutationObserver(syncTarget);
        observer.observe(document.body, {childList: true, subtree: true});
        syncTarget();
        return () => observer.disconnect();
    }, []);

    return (
        <>
            {profilePopoverWidth && Number.isInteger(profilePopoverWidth) ? (
                <style>{`
.user-profile-popover-floating-overlay .user-profile-popover {
    box-sizing: border-box;
    width: ${profilePopoverWidth}px;
    max-width: calc(100vw - 16px);
}
.user-profile-popover .user-profile-popover-content .user-profile-popover__email {
    width: 100%;
    box-sizing: border-box;
    align-items: flex-start;
}
.user-profile-popover .user-profile-popover__email a {
    min-width: 0;
    white-space: normal;
    overflow-wrap: anywhere;
}
`}</style>
            ) : null}
            {target && userId && createPortal(<ProfileFieldsEditor key={userId} pluginUrl={pluginUrl}/>, target)}
        </>
    );
}

function ProfileFieldsEditor({pluginUrl}: ProfileProps) {
    const [reload, setReload] = useState(0);
    const {data, error} = useProfileData<Entry[]>(pluginUrl, 'values', reload);
    if (error) {
        return (
            <div style={{padding: '12px 20px'}}>
                <span role='alert'>{`无法加载自定义属性。${error}`}</span>{' '}
                <button type='button' className='btn btn-default' onClick={() => setReload(reload + 1)}>{'重试'}</button>
            </div>
        );
    }
    if (!data?.length) {
        return null;
    }
    return (
        <section aria-label='自定义个人资料属性'>
            {data.map((entry) => <ProfileFieldRow key={entry.id} entry={entry} pluginUrl={pluginUrl}/>)}
        </section>
    );
}

function ProfileFieldRow({pluginUrl, entry}: ProfileProps & {entry: Entry}) {
    const [value, setValue] = useState(entry.value);
    const [draft, setDraft] = useState<string>();
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState('');

    async function save(text: string) {
        setSaving(true);
        setError('');
        try {
            const result = await requestProfile<{value: string}>(pluginUrl, 'values', {id: entry.id, value: text});
            setValue(result.value);
            setDraft(undefined);
        } catch (failure) {
            setError((failure as Error).message);
        } finally {
            setSaving(false);
        }
    }

    return (
        <div style={{padding: '14px 20px', borderBottom: '1px solid rgba(var(--center-channel-color-rgb), 0.12)'}}>
            <div style={{display: 'flex', alignItems: 'baseline', justifyContent: 'space-between', gap: 8, overflowWrap: 'anywhere'}}>
                <strong>{entry.label}</strong>
                {draft === undefined && <button type='button' className='btn btn-link' style={{padding: 0}} aria-label={`编辑${entry.label}`} onClick={() => setDraft(value)}>{'编辑'}</button>}
            </div>
            {draft === undefined ? (
                <div style={{marginTop: 4, opacity: 0.72, overflowWrap: 'anywhere'}}>{value || '未填写'}</div>
            ) : (
                <form style={{marginTop: 8}} onSubmit={(event) => {
                    event.preventDefault();
                    if (!saving) {
                        void save(draft);
                    }
                }}>
                    <input className='form-control' aria-label={entry.label} value={draft} disabled={saving} onChange={(event) => setDraft(event.target.value)}/>
                    <div style={{display: 'flex', gap: 8, marginTop: 8}}>
                        <button type='submit' className='btn btn-primary' disabled={saving}>{saving ? '保存中…' : '保存'}</button>
                        <button type='button' className='btn btn-default' disabled={saving} onClick={() => {
                            setDraft(undefined);
                            setError('');
                        }}>{'取消'}</button>
                    </div>
                    {error && <p role='alert' style={{marginTop: 8}}>{error}</p>}
                </form>
            )}
        </div>
    );
}

function ProfileCardFields({userId}: {userId: string}) {
    const pluginUrl = useSelector(getPluginUrl);
    const {data} = useProfileData<Entry[]>(pluginUrl, `values?user_id=${encodeURIComponent(userId)}`);
    if (!data?.length) {
        return null;
    }
    return (
        <dl style={{margin: '4px 0', overflowWrap: 'anywhere', whiteSpace: 'normal'}}>
            {data.map(({id, label, value}) => (
                <div key={id} style={{display: 'grid', gridTemplateColumns: 'minmax(0, 2fr) minmax(0, 3fr)', gap: 8, padding: '4px 0'}}>
                    <dt>{label}</dt>
                    <dd style={{margin: 0}}>{value}</dd>
                </div>
            ))}
        </dl>
    );
}

export function ProfileFieldsCard({user, fromWebhook}: CardProps) {
    return user?.id && !user.is_bot && !fromWebhook ? (
        <ErrorBoundary>
            <ProfileCardFields key={user.id} userId={user.id}/>
        </ErrorBoundary>
    ) : null;
}
