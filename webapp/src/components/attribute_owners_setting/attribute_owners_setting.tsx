// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import manifest from 'manifest';
import React, {useCallback, useEffect, useMemo, useRef, useState} from 'react';

import './attribute_owners_setting.scss';

type Owner = {
    user_id: string;
    username: string;
    email: string;
    first_name?: string;
    last_name?: string;
    nickname?: string;
};

type SearchUser = {
    id: string;
    username: string;
    email: string;
    first_name?: string;
    last_name?: string;
    nickname?: string;
    delete_at?: number;
};

const apiBase = `/plugins/${manifest.id}/api/v1`;

const defaultHeaders: HeadersInit = {
    'Content-Type': 'application/json',
    'X-Requested-With': 'XMLHttpRequest',
};

async function readError(res: Response): Promise<string> {
    try {
        const body = await res.json();
        if (body && typeof body === 'object' && 'error' in body && typeof body.error === 'string') {
            return body.error;
        }
        if (body && typeof body === 'object' && 'message' in body && typeof body.message === 'string') {
            return body.message;
        }
    } catch {
        // fall through
    }
    return `Request failed with status ${res.status}`;
}

function displayName(user: {first_name?: string; last_name?: string; nickname?: string; username: string}): string {
    const full = [user.first_name, user.last_name].filter(Boolean).join(' ').trim();
    if (full) {
        return full;
    }
    if (user.nickname) {
        return user.nickname;
    }
    return `@${user.username}`;
}

type Props = {

    // Standard custom-setting props passed by the System Console host.
    // We do not write into the form-state machinery because owners are
    // persisted directly via the plugin REST API into the KV store.
    id?: string;
    disabled?: boolean;
};

const AttributeOwnersSetting: React.FC<Props> = ({disabled}) => {
    const [owners, setOwners] = useState<Owner[]>([]);
    const [loading, setLoading] = useState<boolean>(true);
    const [working, setWorking] = useState<boolean>(false);
    const [error, setError] = useState<string | null>(null);

    const [query, setQuery] = useState<string>('');
    const [results, setResults] = useState<SearchUser[]>([]);
    const [searchOpen, setSearchOpen] = useState<boolean>(false);
    const [searching, setSearching] = useState<boolean>(false);

    const containerRef = useRef<HTMLDivElement | null>(null);
    const searchSeq = useRef<number>(0);

    const ownerIds = useMemo(() => new Set(owners.map((o) => o.user_id)), [owners]);

    const refresh = useCallback(async () => {
        try {
            setError(null);
            const res = await fetch(`${apiBase}/owners`, {
                method: 'GET',
                credentials: 'include',
                headers: defaultHeaders,
            });
            if (!res.ok) {
                throw new Error(await readError(res));
            }
            const body = await res.json() as {owners: Owner[]};
            setOwners(body.owners ?? []);
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setLoading(false);
        }
    }, []);

    useEffect(() => {
        refresh();
    }, [refresh]);

    useEffect(() => {
        if (!query.trim()) {
            setResults([]);
            return undefined;
        }

        const seq = ++searchSeq.current;
        const handle = window.setTimeout(async () => {
            try {
                setSearching(true);
                const res = await fetch('/api/v4/users/search', {
                    method: 'POST',
                    credentials: 'include',
                    headers: defaultHeaders,
                    body: JSON.stringify({term: query.trim(), limit: 10, allow_inactive: false}),
                });
                if (!res.ok) {
                    throw new Error(await readError(res));
                }
                const body = await res.json() as SearchUser[];
                if (seq === searchSeq.current) {
                    setResults(Array.isArray(body) ? body : []);
                }
            } catch (err) {
                if (seq === searchSeq.current) {
                    setError(err instanceof Error ? err.message : String(err));
                    setResults([]);
                }
            } finally {
                if (seq === searchSeq.current) {
                    setSearching(false);
                }
            }
        }, 250);

        return () => window.clearTimeout(handle);
    }, [query]);

    useEffect(() => {
        const handler = (event: MouseEvent) => {
            if (!containerRef.current) {
                return;
            }
            if (!containerRef.current.contains(event.target as Node)) {
                setSearchOpen(false);
            }
        };
        document.addEventListener('mousedown', handler);
        return () => document.removeEventListener('mousedown', handler);
    }, []);

    const addOwner = useCallback(async (userID: string) => {
        if (disabled || working) {
            return;
        }
        try {
            setError(null);
            setWorking(true);
            const res = await fetch(`${apiBase}/owners`, {
                method: 'POST',
                credentials: 'include',
                headers: defaultHeaders,
                body: JSON.stringify({user_id: userID}),
            });
            if (!res.ok) {
                throw new Error(await readError(res));
            }
            const body = await res.json() as {owners: Owner[]};
            setOwners(body.owners ?? []);
            setQuery('');
            setResults([]);
            setSearchOpen(false);
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setWorking(false);
        }
    }, [disabled, working]);

    const removeOwner = useCallback(async (userID: string) => {
        if (disabled || working) {
            return;
        }
        try {
            setError(null);
            setWorking(true);
            const res = await fetch(`${apiBase}/owners/${encodeURIComponent(userID)}`, {
                method: 'DELETE',
                credentials: 'include',
                headers: defaultHeaders,
            });
            if (!res.ok) {
                throw new Error(await readError(res));
            }
            const body = await res.json() as {owners: Owner[]};
            setOwners(body.owners ?? []);
        } catch (err) {
            setError(err instanceof Error ? err.message : String(err));
        } finally {
            setWorking(false);
        }
    }, [disabled, working]);

    const filteredResults = useMemo(() => {
        return results.filter((u) => !u.delete_at && !ownerIds.has(u.id));
    }, [results, ownerIds]);

    return (
        <div
            ref={containerRef}
            className='AttributeOwnersSetting'
        >
            <div className='AttributeOwnersSetting__chips'>
                {loading && (
                    <span className='AttributeOwnersSetting__placeholder'>{'Loading…'}</span>
                )}
                {!loading && owners.length === 0 && (
                    <span className='AttributeOwnersSetting__placeholder'>{'No attribute owners configured yet.'}</span>
                )}
                {owners.map((owner) => (
                    <span
                        key={owner.user_id}
                        className='AttributeOwnersSetting__chip'
                    >
                        <span className='AttributeOwnersSetting__chip-text'>
                            {displayName(owner)}
                            <span className='AttributeOwnersSetting__chip-username'>{` @${owner.username}`}</span>
                        </span>
                        <button
                            type='button'
                            aria-label={`Remove ${owner.username}`}
                            className='AttributeOwnersSetting__chip-remove'
                            disabled={disabled || working}
                            onClick={() => removeOwner(owner.user_id)}
                        >
                            {'×'}
                        </button>
                    </span>
                ))}
            </div>

            <div className='AttributeOwnersSetting__search'>
                <input
                    type='text'
                    className='form-control AttributeOwnersSetting__search-input'
                    placeholder='Search users by name, username, or email…'
                    value={query}
                    disabled={disabled || working}
                    onFocus={() => setSearchOpen(true)}
                    onChange={(e) => {
                        setQuery(e.target.value);
                        setSearchOpen(true);
                    }}
                />
                {searchOpen && query.trim().length > 0 && (
                    <div className='AttributeOwnersSetting__results'>
                        {searching && (
                            <div className='AttributeOwnersSetting__result AttributeOwnersSetting__result--placeholder'>
                                {'Searching…'}
                            </div>
                        )}
                        {!searching && filteredResults.length === 0 && (
                            <div className='AttributeOwnersSetting__result AttributeOwnersSetting__result--placeholder'>
                                {'No matching users.'}
                            </div>
                        )}
                        {filteredResults.map((user) => (
                            <button
                                type='button'
                                key={user.id}
                                className='AttributeOwnersSetting__result'
                                disabled={disabled || working}
                                onClick={() => addOwner(user.id)}
                            >
                                <span className='AttributeOwnersSetting__result-name'>
                                    {displayName(user)}
                                </span>
                                <span className='AttributeOwnersSetting__result-meta'>
                                    {`@${user.username}`}{user.email ? ` · ${user.email}` : ''}
                                </span>
                            </button>
                        ))}
                    </div>
                )}
            </div>

            {error && (
                <div className='AttributeOwnersSetting__error'>{error}</div>
            )}
        </div>
    );
};

export default AttributeOwnersSetting;
