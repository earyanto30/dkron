import { useState } from 'react';
import KeyIcon from '@mui/icons-material/VpnKey';
import { IconButton, Menu, MenuItem, Tooltip } from '@mui/material';
import { useGetList } from 'react-admin';

// Inserts a reference to a credential, the server replaces it when the job runs.
export const CredentialMenu = ({ onSelect }: { onSelect: (reference: string) => void }) => {
    const [anchor, setAnchor] = useState<HTMLElement | null>(null);
    const { data = [], isPending, error } = useGetList(
        'credentials',
        { pagination: { page: 1, perPage: 1000 }, sort: { field: 'name', order: 'ASC' } },
        { enabled: Boolean(anchor) }
    );
    const item = (label: string, reference: string) => (
        <MenuItem key={reference} onClick={() => { setAnchor(null); onSelect(reference); }}>{label}</MenuItem>
    );
    return (
        <>
            <Tooltip title="Insert a credential">
                <IconButton aria-label="Insert a credential" onClick={event => setAnchor(event.currentTarget)}>
                    <KeyIcon />
                </IconButton>
            </Tooltip>
            <Menu anchorEl={anchor} open={Boolean(anchor)} onClose={() => setAnchor(null)}>
                {data.flatMap(({ name, type }) => (type === 'username_password'
                    ? [
                        item(`${name}: username`, `{{credential:${name}:username}}`),
                        item(`${name}: password`, `{{credential:${name}}}`),
                    ]
                    : [item(name, `{{credential:${name}}}`)]))}
                {!data.length && (
                    <MenuItem disabled>
                        {error ? error.message : isPending ? 'Loading...' : 'There are no credentials you can use'}
                    </MenuItem>
                )}
            </Menu>
        </>
    );
};
