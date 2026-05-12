// Copyright (c) 2015-present Mattermost, Inc. All Rights Reserved.
// See LICENSE.txt for license information.

import React, {useEffect, useState} from 'react';

import UserPicker from './user_picker';

import type {AttributeOption, AttributeType, MattermostUser} from '../../api/client';
import {mattermost, userDisplayName} from '../../api/client';

export type ValueDescriptor = {
    fieldID: string;
    name: string;
    type: AttributeType;
    options: AttributeOption[];
    readOnly: boolean;
};

type Props = {
    descriptor: ValueDescriptor;
    value: unknown;
    onChange: (value: unknown) => void;
};

// ValueEditor renders the right input for a CPA value based on its
// type. The shape of `value` matches the way Mattermost stores it: a
// string for text/date/select/user, or an array of strings for
// multiselect/multiuser. `null` represents "no value yet".
const ValueEditor: React.FC<Props> = ({descriptor, value, onChange}) => {
    const disabled = descriptor.readOnly;

    switch (descriptor.type) {
    case 'text':
        return (
            <input
                type='text'
                className='form-control ValueEditor__input'
                value={asString(value)}
                disabled={disabled}
                placeholder={disabled ? '' : 'Enter a value'}
                onChange={(e) => onChange(e.target.value || null)}
            />
        );

    case 'date':
        return (
            <input
                type='date'
                className='form-control ValueEditor__input'
                value={asString(value)}
                disabled={disabled}
                onChange={(e) => onChange(e.target.value || null)}
            />
        );

    case 'select':
        return (
            <select
                className='form-control ValueEditor__input'
                value={asString(value)}
                disabled={disabled}
                onChange={(e) => onChange(e.target.value || null)}
            >
                <option value=''>{disabled ? '—' : 'Select an option…'}</option>
                {descriptor.options.map((opt) => (
                    <option
                        key={opt.id ?? opt.name}
                        value={opt.id ?? ''}
                    >
                        {opt.name}
                    </option>
                ))}
            </select>
        );

    case 'multiselect': {
        const selected = new Set(asStringArray(value));
        return (
            <div className='ValueEditor__multiselect'>
                {descriptor.options.length === 0 && (
                    <span className='ValueEditor__placeholder'>{'No options defined.'}</span>
                )}
                {descriptor.options.map((opt) => {
                    const id = opt.id ?? '';
                    const checked = selected.has(id);
                    return (
                        <label
                            key={opt.id ?? opt.name}
                            className={`ValueEditor__check ${checked ? 'is-checked' : ''}`}
                        >
                            <input
                                type='checkbox'
                                disabled={disabled}
                                checked={checked}
                                onChange={(e) => {
                                    const next = new Set(selected);
                                    if (e.target.checked) {
                                        next.add(id);
                                    } else {
                                        next.delete(id);
                                    }
                                    const arr = Array.from(next).filter(Boolean);
                                    onChange(arr.length === 0 ? null : arr);
                                }}
                            />
                            <span>{opt.name}</span>
                        </label>
                    );
                })}
            </div>
        );
    }

    case 'user':
        return (
            <SingleUserValue
                value={asString(value)}
                disabled={disabled}
                onChange={(id) => onChange(id || null)}
            />
        );

    case 'multiuser':
        return (
            <MultiUserValue
                value={asStringArray(value)}
                disabled={disabled}
                onChange={(ids) => onChange(ids.length === 0 ? null : ids)}
            />
        );

    default:
        return (
            <span className='ValueEditor__placeholder'>{`Unsupported type: ${descriptor.type}`}</span>
        );
    }
};

const SingleUserValue: React.FC<{value: string; disabled: boolean; onChange: (id: string) => void}> = ({
    value,
    disabled,
    onChange,
}) => {
    const [user, setUser] = useState<MattermostUser | null>(null);
    useEffect(() => {
        let cancelled = false;
        if (!value) {
            setUser(null);
            return () => {
                cancelled = true;
            };
        }
        mattermost.getUser(value).then((u) => {
            if (!cancelled) {
                setUser(u);
            }
        });
        return () => {
            cancelled = true;
        };
    }, [value]);

    if (value && !user) {
        return (
            <div className='ValueEditor__chip-row'>
                <span className='ValueEditor__placeholder'>{'Loading user…'}</span>
            </div>
        );
    }
    if (user) {
        return (
            <div className='ValueEditor__chip-row'>
                <span className='ValueEditor__chip'>
                    {userDisplayName(user)}
                    <span className='ValueEditor__chip-meta'>{` @${user.username}`}</span>
                    {!disabled && (
                        <button
                            type='button'
                            className='ValueEditor__chip-remove'
                            aria-label='Clear value'
                            onClick={() => onChange('')}
                        >
                            {'×'}
                        </button>
                    )}
                </span>
            </div>
        );
    }
    return (
        <UserPicker
            disabled={disabled}
            onSelect={(u) => onChange(u.id)}
        />
    );
};

const MultiUserValue: React.FC<{value: string[]; disabled: boolean; onChange: (ids: string[]) => void}> = ({
    value,
    disabled,
    onChange,
}) => {
    const [users, setUsers] = useState<Record<string, MattermostUser>>({});
    useEffect(() => {
        let cancelled = false;
        Promise.all(value.map((id) => mattermost.getUser(id))).then((results) => {
            if (cancelled) {
                return;
            }
            const map: Record<string, MattermostUser> = {};
            results.forEach((u, i) => {
                if (u) {
                    map[value[i]] = u;
                }
            });
            setUsers(map);
        });
        return () => {
            cancelled = true;
        };
    }, [value]);

    return (
        <div>
            <div className='ValueEditor__chip-row'>
                {value.map((id) => {
                    const u = users[id];
                    return (
                        <span
                            key={id}
                            className='ValueEditor__chip'
                        >
                            {u ? userDisplayName(u) : id}
                            {u && <span className='ValueEditor__chip-meta'>{` @${u.username}`}</span>}
                            {!disabled && (
                                <button
                                    type='button'
                                    className='ValueEditor__chip-remove'
                                    aria-label='Remove user'
                                    onClick={() => onChange(value.filter((x) => x !== id))}
                                >
                                    {'×'}
                                </button>
                            )}
                        </span>
                    );
                })}
            </div>
            {!disabled && (
                <UserPicker
                    excludeUserIDs={value}
                    placeholder='Add a user…'
                    onSelect={(u) => onChange(Array.from(new Set([...value, u.id])))}
                />
            )}
        </div>
    );
};

function asString(value: unknown): string {
    if (value === null || value === undefined) {
        return '';
    }
    if (typeof value === 'string') {
        return value;
    }
    return '';
}

function asStringArray(value: unknown): string[] {
    if (Array.isArray(value)) {
        return value.filter((v): v is string => typeof v === 'string');
    }
    return [];
}

export default ValueEditor;
