// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useCallback, useEffect, useMemo, useState} from 'react';

import ValueEditor, {type ValueDescriptor} from './value_editor';

import type {AttributeResponse, MattermostUser, UserAttributeValues} from '../../api/client';
import {api, mattermost, userDisplayName} from '../../api/client';

type Props = {
    attributes: AttributeResponse[];
};

const PER_PAGE = 30;

// UsersTab mirrors the admin console "system_users" page: a search bar
// at the top, a flat user table below, and a per-user detail panel
// when a row is selected. The detail panel is the only piece scoped
// to this plugin -- it surfaces just the attributes the caller can
// manage (owner or delegate).
const UsersTab: React.FC<Props> = ({attributes}) => {
    const [query, setQuery] = useState('');
    const [results, setResults] = useState<MattermostUser[]>([]);
    const [page, setPage] = useState(0);
    const [hasMore, setHasMore] = useState(false);
    const [loading, setLoading] = useState(true);
    const [error, setError] = useState<string | null>(null);
    const [selectedUserID, setSelectedUserID] = useState<string | null>(null);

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
    const selectedUser = useMemo(
        () => results.find((u) => u.id === selectedUserID) ?? null,
        [results, selectedUserID],
    );

    return (
        <div className='UsersTable'>
            <header className='UsersTable__header'>
                <div>
                    <h3>{'Users'}</h3>
                    <p className='AttrTable__hint'>
                        {'Search for a user, then assign values for the attributes you can manage.'}
                    </p>
                </div>
                <div className='UsersTable__search-wrap'>
                    <i className='icon icon-magnify UsersTable__search-icon'/>
                    <input
                        type='text'
                        className='form-control UsersTable__search'
                        placeholder='Search users by name, username, or email…'
                        value={query}
                        onChange={(e) => setQuery(e.target.value)}
                    />
                </div>
            </header>

            {noAttributes && (
                <div className='UsersTable__empty-banner'>
                    {'You do not own or hold delegate rights on any attribute. ' +
                        'Ask an attribute owner to delegate one to you, or create your own from the Attributes tab.'}
                </div>
            )}

            <div className='UsersTable__scroll'>
                <table className='AttrTable__table'>
                    <thead>
                        <tr>
                            <th>{'Name'}</th>
                            <th>{'Username'}</th>
                            <th>{'Email'}</th>
                            <th className='AttrTable__actions-col'>{''}</th>
                        </tr>
                    </thead>
                    <tbody>
                        {loading && (
                            <tr>
                                <td
                                    colSpan={4}
                                    className='AttrTable__empty-row'
                                >
                                    {'Loading users…'}
                                </td>
                            </tr>
                        )}
                        {!loading && error && (
                            <tr>
                                <td
                                    colSpan={4}
                                    className='AttrTable__empty-row'
                                >
                                    <span className='AttrPanel__error'>{error}</span>
                                </td>
                            </tr>
                        )}
                        {!loading && !error && results.length === 0 && (
                            <tr>
                                <td
                                    colSpan={4}
                                    className='AttrTable__empty-row'
                                >
                                    {'No users found.'}
                                </td>
                            </tr>
                        )}
                        {!loading && !error && results.map((u) => (
                            <tr
                                key={u.id}
                                className={`UsersTable__row ${selectedUserID === u.id ? 'is-active' : ''}`}
                            >
                                <td>{userDisplayName(u)}</td>
                                <td>{`@${u.username}`}</td>
                                <td>{u.email || ''}</td>
                                <td className='AttrTable__actions-col'>
                                    <button
                                        type='button'
                                        className='AttrTable__secondary-button'
                                        disabled={noAttributes}
                                        onClick={() => setSelectedUserID(u.id)}
                                    >
                                        {selectedUserID === u.id ? 'Editing' : 'Manage attributes'}
                                    </button>
                                </td>
                            </tr>
                        ))}
                    </tbody>
                </table>
            </div>

            {!query.trim() && (
                <div className='UsersTable__pager'>
                    <button
                        type='button'
                        className='AttrTable__secondary-button'
                        disabled={page === 0 || loading}
                        onClick={() => setPage((p) => Math.max(0, p - 1))}
                    >
                        {'Previous'}
                    </button>
                    <span className='UsersTable__page-label'>{`Page ${page + 1}`}</span>
                    <button
                        type='button'
                        className='AttrTable__secondary-button'
                        disabled={!hasMore || loading}
                        onClick={() => setPage((p) => p + 1)}
                    >
                        {'Next'}
                    </button>
                </div>
            )}

            {!noAttributes && selectedUserID && (
                <UserAssignmentPanel
                    key={selectedUserID}
                    userID={selectedUserID}
                    fallbackUser={selectedUser}
                    attributes={attributes}
                    onClose={() => setSelectedUserID(null)}
                />
            )}
        </div>
    );
};

const UserAssignmentPanel: React.FC<{
    userID: string;
    fallbackUser: MattermostUser | null;
    attributes: AttributeResponse[];
    onClose: () => void;
}> = ({userID, fallbackUser, attributes, onClose}) => {
    const [user, setUser] = useState<MattermostUser | null>(fallbackUser);
    const [serverValues, setServerValues] = useState<UserAttributeValues>({});
    const [draft, setDraft] = useState<UserAttributeValues>({});
    const [loading, setLoading] = useState(true);
    const [saving, setSaving] = useState(false);
    const [error, setError] = useState<string | null>(null);

    const reload = useCallback(async () => {
        try {
            setError(null);
            setLoading(true);
            const [u, values] = await Promise.all([
                mattermost.getUser(userID),
                api.getUserValues(userID),
            ]);
            if (u) {
                setUser(u);
            }
            setServerValues(values);
            setDraft(values);
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setLoading(false);
        }
    }, [userID]);

    useEffect(() => {
        reload();
    }, [reload]);

    // Build descriptors from `attributes` (the full manageable list)
    // and join the current value for each by field id. This matches
    // mattermost-server's API split: schema and values are fetched
    // separately and stitched on the client.
    const descriptors = useMemo<ValueDescriptor[]>(() => {
        return attributes.map((attr) => ({
            fieldID: attr.id,
            name: attr.name,
            type: attr.type,
            options: attr.attrs.options ?? [],
            readOnly: false,
        }));
    }, [attributes]);

    const dirty = useMemo(() => {
        return descriptors.some((d) => {
            return JSON.stringify(draft[d.fieldID] ?? null) !== JSON.stringify(serverValues[d.fieldID] ?? null);
        });
    }, [descriptors, draft, serverValues]);

    const save = useCallback(async () => {
        try {
            setError(null);
            setSaving(true);
            const changed: UserAttributeValues = {};
            for (const d of descriptors) {
                const next = draft[d.fieldID] ?? null;
                if (JSON.stringify(next) !== JSON.stringify(serverValues[d.fieldID] ?? null)) {
                    changed[d.fieldID] = next;
                }
            }
            if (Object.keys(changed).length > 0) {
                const resp = await api.setUserValues(userID, changed);
                setServerValues(resp);
                setDraft(resp);
            }
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setSaving(false);
        }
    }, [descriptors, draft, serverValues, userID]);

    if (loading) {
        return (
            <div className='AttrPanel'>
                <p className='AttrPanel__placeholder'>{'Loading user…'}</p>
            </div>
        );
    }

    if (!user) {
        return (
            <div className='AttrPanel'>
                <p className='AttrPanel__error'>{'User not found.'}</p>
            </div>
        );
    }

    return (
        <div className='AttrPanel'>
            <header className='AttrPanel__header'>
                <div className='AttrPanel__title-row'>
                    <h2>{userDisplayName(user)}</h2>
                    <button
                        type='button'
                        className='AttrTable__secondary-button AttrPanel__close'
                        onClick={onClose}
                        aria-label='Close'
                    >
                        {'Close'}
                    </button>
                </div>
                <p>{`@${user.username}${user.email ? ` · ${user.email}` : ''}`}</p>
            </header>

            {descriptors.length === 0 && (
                <p className='AttrPanel__placeholder'>
                    {'You do not have permission to manage any attributes for this user.'}
                </p>
            )}

            {descriptors.map((descriptor) => {
                const attr = attributes.find((a) => a.id === descriptor.fieldID);
                return (
                    <div
                        key={descriptor.fieldID}
                        className='AttrPanel__field'
                    >
                        <label>
                            {descriptor.name}
                            {attr && (
                                <span className='AttrPanel__role-meta'>
                                    {` · ${attr.caller_role === 'owner' ? 'You own this attribute' : 'Delegated to you'}`}
                                </span>
                            )}
                        </label>
                        <ValueEditor
                            descriptor={descriptor}
                            value={draft[descriptor.fieldID] ?? null}
                            onChange={(next) => setDraft((prev) => ({...prev, [descriptor.fieldID]: next}))}
                        />
                    </div>
                );
            })}

            {error && <div className='AttrPanel__error'>{error}</div>}

            {descriptors.length > 0 && (
                <div className='AttrPanel__actions'>
                    <button
                        type='button'
                        className='AttrTable__secondary-button'
                        disabled={saving || !dirty}
                        onClick={() => setDraft(serverValues)}
                    >
                        {'Discard changes'}
                    </button>
                    <button
                        type='button'
                        className='AttrTable__primary-button'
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
