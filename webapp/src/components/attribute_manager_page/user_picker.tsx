// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useEffect, useMemo, useRef, useState} from 'react';

import type {MattermostUser} from '../../api/client';
import {mattermost, userDisplayName} from '../../api/client';

type Props = {
    placeholder?: string;
    excludeUserIDs?: string[];
    disabled?: boolean;
    onSelect: (user: MattermostUser) => void;
};

// UserPicker is a small, debounced autocomplete that calls
// `/api/v4/users/search` with the caller's session. Reused for the
// delegate picker on attributes and the user-multiselect value editor.
const UserPicker: React.FC<Props> = ({placeholder, excludeUserIDs, disabled, onSelect}) => {
    const [query, setQuery] = useState('');
    const [results, setResults] = useState<MattermostUser[]>([]);
    const [open, setOpen] = useState(false);
    const [searching, setSearching] = useState(false);
    const containerRef = useRef<HTMLDivElement | null>(null);
    const searchSeq = useRef(0);
    const excluded = useMemo(() => new Set(excludeUserIDs ?? []), [excludeUserIDs]);

    useEffect(() => {
        if (!query.trim()) {
            setResults([]);
            return undefined;
        }
        const seq = ++searchSeq.current;
        const handle = window.setTimeout(async () => {
            try {
                setSearching(true);
                const users = await mattermost.searchUsers(query.trim(), 10);
                if (seq === searchSeq.current) {
                    setResults(users);
                }
            } catch {
                if (seq === searchSeq.current) {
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
                setOpen(false);
            }
        };
        document.addEventListener('mousedown', handler);
        return () => document.removeEventListener('mousedown', handler);
    }, []);

    const filtered = useMemo(
        () => results.filter((u) => !u.delete_at && !excluded.has(u.id)),
        [results, excluded],
    );

    return (
        <div
            ref={containerRef}
            className='UserPicker'
        >
            <input
                type='text'
                className='form-control UserPicker__input'
                placeholder={placeholder ?? 'Search for a user…'}
                value={query}
                disabled={disabled}
                onFocus={() => setOpen(true)}
                onChange={(e) => {
                    setQuery(e.target.value);
                    setOpen(true);
                }}
            />
            {open && query.trim().length > 0 && (
                <div className='UserPicker__menu'>
                    {searching && (
                        <div className='UserPicker__placeholder'>{'Searching…'}</div>
                    )}
                    {!searching && filtered.length === 0 && (
                        <div className='UserPicker__placeholder'>{'No matching users.'}</div>
                    )}
                    {filtered.map((user) => (
                        <button
                            type='button'
                            key={user.id}
                            className='UserPicker__option'
                            disabled={disabled}
                            onClick={() => {
                                onSelect(user);
                                setQuery('');
                                setResults([]);
                                setOpen(false);
                            }}
                        >
                            <span className='UserPicker__option-name'>{userDisplayName(user)}</span>
                            <span className='UserPicker__option-meta'>
                                {`@${user.username}${user.email ? ` · ${user.email}` : ''}`}
                            </span>
                        </button>
                    ))}
                </div>
            )}
        </div>
    );
};

export default UserPicker;
