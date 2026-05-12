// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useCallback, useEffect, useMemo, useState} from 'react';

import ValueEditor, {type ValueDescriptor} from './value_editor';

import type {AttributeView, MattermostUser, UserValueView} from '../../api/client';
import {api, mattermost, userDisplayName} from '../../api/client';

type Props = {
    attributes: AttributeView[];
};

const PER_PAGE = 30;

// UsersTab is the per-user value-assignment view. The left column is a
// search-and-paginate user list mirroring the spirit of System Console
// > User Management; the right column is a per-user editor that only
// surfaces attributes the caller can manage.
const UsersTab: React.FC<Props> = ({attributes}) => {
    const [query, setQuery] = useState('');
    const [results, setResults] = useState<MattermostUser[]>([]);
    const [page, setPage] = useState(0);
    const [hasMore, setHasMore] = useState(false);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState<string | null>(null);

    const [selectedUserID, setSelectedUserID] = useState<string | null>(null);

    // Reset to first page when the search term changes.
    useEffect(() => {
        setPage(0);
    }, [query]);

    useEffect(() => {
        let cancelled = false;
        async function load() {
            try {
                setLoading(true);
                setError(null);
                if (query.trim()) {
                    const found = await mattermost.searchUsers(query.trim(), 50);
                    if (!cancelled) {
                        setResults(found);
                        setHasMore(false);
                    }
                } else {
                    const list = await mattermost.listUsers(page, PER_PAGE);
                    if (!cancelled) {
                        setResults(list);
                        setHasMore(list.length === PER_PAGE);
                    }
                }
            } catch (err) {
                if (!cancelled) {
                    setError(err instanceof Error ? err.message : String(err));
                    setResults([]);
                    setHasMore(false);
                }
            } finally {
                if (!cancelled) {
                    setLoading(false);
                }
            }
        }
        load();
        return () => {
            cancelled = true;
        };
    }, [query, page]);

    const noAttributes = attributes.length === 0;

    return (
        <div className='UsersTab'>
            <aside className='UsersTab__sidebar'>
                <div className='UsersTab__sidebar-header'>
                    <h3>{'Users'}</h3>
                    <input
                        type='text'
                        className='form-control UsersTab__search'
                        placeholder='Search by name, username, or email…'
                        value={query}
                        onChange={(e) => setQuery(e.target.value)}
                    />
                </div>
                {loading && <div className='UsersTab__placeholder'>{'Loading users…'}</div>}
                {!loading && error && <div className='UsersTab__error'>{error}</div>}
                {!loading && !error && results.length === 0 && (
                    <div className='UsersTab__placeholder'>{'No users found.'}</div>
                )}
                <ul className='UsersTab__list'>
                    {results.map((u) => (
                        <li key={u.id}>
                            <button
                                type='button'
                                className={`UsersTab__list-item ${selectedUserID === u.id ? 'is-active' : ''}`}
                                onClick={() => setSelectedUserID(u.id)}
                            >
                                <span className='UsersTab__list-name'>{userDisplayName(u)}</span>
                                <span className='UsersTab__list-meta'>{`@${u.username}${u.email ? ` · ${u.email}` : ''}`}</span>
                            </button>
                        </li>
                    ))}
                </ul>
                {!query.trim() && (
                    <div className='UsersTab__pager'>
                        <button
                            type='button'
                            className='AttrTab__secondary-button'
                            disabled={page === 0 || loading}
                            onClick={() => setPage((p) => Math.max(0, p - 1))}
                        >
                            {'Previous'}
                        </button>
                        <span className='UsersTab__page-label'>{`Page ${page + 1}`}</span>
                        <button
                            type='button'
                            className='AttrTab__secondary-button'
                            disabled={!hasMore || loading}
                            onClick={() => setPage((p) => p + 1)}
                        >
                            {'Next'}
                        </button>
                    </div>
                )}
            </aside>

            <section className='UsersTab__detail'>
                {noAttributes && (
                    <div className='AttrTab__empty'>
                        <h2>{'Nothing to assign yet'}</h2>
                        <p>{'You do not own or hold delegate rights on any attribute. Ask an attribute owner to delegate one to you, or create your own from the Attributes tab.'}</p>
                    </div>
                )}
                {!noAttributes && !selectedUserID && (
                    <div className='AttrTab__empty'>
                        <h2>{'Select a user'}</h2>
                        <p>{'Pick a user on the left to view and edit the attribute values you can manage.'}</p>
                    </div>
                )}
                {!noAttributes && selectedUserID && (
                    <UserAssignmentPanel
                        key={selectedUserID}
                        userID={selectedUserID}
                        attributes={attributes}
                    />
                )}
            </section>
        </div>
    );
};

const UserAssignmentPanel: React.FC<{
    userID: string;
    attributes: AttributeView[];
}> = ({userID, attributes}) => {
    const [user, setUser] = useState<MattermostUser | null>(null);
    const [values, setValues] = useState<UserValueView[]>([]);
    const [draft, setDraft] = useState<Record<string, unknown>>({});
    const [loading, setLoading] = useState(true);
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState<string | null>(null);

    const reload = useCallback(async () => {
        try {
            setError(null);
            setLoading(true);
            const [u, v] = await Promise.all([
                mattermost.getUser(userID),
                api.getUserValues(userID),
            ]);
            setUser(u);
            setValues(v.values);
            setDraft(Object.fromEntries(v.values.map((entry) => [entry.field_id, entry.value])));
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setLoading(false);
        }
    }, [userID]);

    useEffect(() => {
        reload();
    }, [reload]);

    const descriptors = useMemo<ValueDescriptor[]>(() => {
        return values.map((v) => {
            const attr = attributes.find((a) => a.field_id === v.field_id);
            return {
                fieldID: v.field_id,
                name: v.name,
                type: v.type,
                options: attr?.options ?? [],
                readOnly: false, // server already filtered to manageable attrs
            };
        });
    }, [values, attributes]);

    const dirty = useMemo(() => {
        return values.some((v) => JSON.stringify(draft[v.field_id] ?? null) !== JSON.stringify(v.value ?? null));
    }, [draft, values]);

    const save = useCallback(async () => {
        try {
            setError(null);
            setSaving(true);
            const changed: Record<string, unknown> = {};
            for (const v of values) {
                const next = draft[v.field_id] ?? null;
                if (JSON.stringify(next) !== JSON.stringify(v.value ?? null)) {
                    changed[v.field_id] = next;
                }
            }
            if (Object.keys(changed).length > 0) {
                const resp = await api.setUserValues(userID, changed);
                setValues(resp.values);
                setDraft(Object.fromEntries(resp.values.map((entry) => [entry.field_id, entry.value])));
            }
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setSaving(false);
        }
    }, [draft, values, userID]);

    if (loading) {
        return <div className='AttrDetail__placeholder'>{'Loading user…'}</div>;
    }

    if (!user) {
        return <div className='AttrDetail__error'>{'User not found.'}</div>;
    }

    return (
        <div className='AttrDetail'>
            <header className='AttrDetail__header'>
                <h2>{userDisplayName(user)}</h2>
                <p>
                    {`@${user.username}${user.email ? ` · ${user.email}` : ''}`}
                </p>
            </header>

            {descriptors.length === 0 && (
                <p className='AttrDetail__placeholder'>
                    {'You do not have permission to manage any attributes for this user.'}
                </p>
            )}

            {descriptors.map((descriptor) => {
                const value = draft[descriptor.fieldID] ?? null;
                const attr = attributes.find((a) => a.field_id === descriptor.fieldID);
                return (
                    <div
                        key={descriptor.fieldID}
                        className='AttrDetail__field'
                    >
                        <label>
                            {descriptor.name}
                            {attr && (
                                <span className='AttrDetail__role-meta'>
                                    {` · ${attr.caller_role === 'owner' ? 'You own this attribute' : 'Delegated to you'}`}
                                </span>
                            )}
                        </label>
                        <ValueEditor
                            descriptor={descriptor}
                            value={value}
                            onChange={(next) => setDraft((prev) => ({...prev, [descriptor.fieldID]: next}))}
                        />
                    </div>
                );
            })}

            {error && <div className='AttrDetail__error'>{error}</div>}

            {descriptors.length > 0 && (
                <div className='AttrDetail__actions'>
                    <button
                        type='button'
                        className='AttrTab__secondary-button'
                        disabled={saving || !dirty}
                        onClick={() =>
                            setDraft(Object.fromEntries(values.map((v) => [v.field_id, v.value])))
                        }
                    >
                        {'Discard changes'}
                    </button>
                    <button
                        type='button'
                        className='AttrTab__primary-button'
                        disabled={saving || !dirty}
                        onClick={save}
                    >
                        {saving ? 'Saving…' : 'Save values'}
                    </button>
                </div>
            )}
        </div>
    );
};

export default UsersTab;
