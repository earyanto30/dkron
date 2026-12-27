import { ReactNode, useEffect, useState } from 'react';
import {
    Button as RaButton,
    ValidationError,
    useInput,
    useListContext,
    useNotify,
    useRefresh,
} from 'react-admin';
import {
    Autocomplete,
    Box,
    Button,
    Dialog,
    DialogActions,
    DialogContent,
    DialogTitle,
    List,
    ListItemButton,
    ListItemIcon,
    ListItemText,
    TextField,
    Typography,
} from '@mui/material';
import FolderIcon from '@mui/icons-material/Folder';
import FolderOpenIcon from '@mui/icons-material/FolderOpen';
import FolderOffIcon from '@mui/icons-material/FolderOff';
import DriveFileMoveIcon from '@mui/icons-material/DriveFileMove';
import WorkspacesIcon from '@mui/icons-material/AllInbox';
import { apiUrl, httpClient } from '../dataProvider';

const validFolder = new RegExp('^[\\p{L}\\p{N}_.-]+([ /][\\p{L}\\p{N}_.-]+)*$', 'u');

// Same rules as the API, which ignores slashes and spaces around the path
export const folderError = (folder = '') => {
    const path = folder.trim().replace(/^\/+|\/+$/g, '');
    return !path || validFolder.test(path)
        ? undefined
        : "Use letters, numbers, single spaces, '_', '.' or '-', and '/' between folders.";
};

interface Folder {
    path: string;
    jobs: number;
}

// Use a value that changes when the jobs change, to load them again.
const useFolders = (version?: unknown) => {
    const [folders, setFolders] = useState<Folder[]>([]);
    useEffect(() => {
        httpClient(`${apiUrl}/folders`).then(
            ({ json }) => setFolders(json),
            () => undefined // the request of the jobs shows the error
        );
    }, [version]);
    return folders;
};

// Adds the parents that have no jobs of their own. The count of each folder includes its subfolders.
const buildTree = (folders: Folder[]) => {
    const total: Record<string, number> = {};
    for (const { path, jobs } of folders) {
        if (!path) continue;
        const parts = path.split('/');
        parts.forEach((_, i) => {
            const parent = parts.slice(0, i + 1).join('/');
            total[parent] = (total[parent] ?? 0) + jobs;
        });
    }
    // Compares the parts, so subfolders come right after their parent
    return Object.keys(total)
        .sort((a, b) => a.split('/').join('\0') < b.split('/').join('\0') ? -1 : 1)
        .map(path => ({ path, jobs: total[path] }));
};

const isInside = (path: string, folder: string) => path === folder || path.startsWith(`${folder}/`);

export const FolderTree = () => {
    const { data, filterValues, setFilters, displayedFilters } = useListContext();
    const folders = useFolders(data);
    const tree = buildTree(folders);
    const selected: string = filterValues.folder ?? '';
    if (!tree.length && !selected) return null;

    const all = folders.reduce((sum, { jobs }) => sum + jobs, 0);
    const unfiled = folders.find(({ path }) => !path)?.jobs ?? 0;
    const select = (folder: string) => {
        const { folder: _, ...filters } = filterValues;
        setFilters(folder ? { ...filters, folder } : filters, displayedFilters);
    };
    const item = (path: string, label: string, jobs: number, Icon: typeof FolderIcon, depth = 0) => (
        <ListItemButton
            key={path}
            dense
            selected={selected === path}
            aria-current={selected === path ? 'true' : undefined}
            onClick={() => select(path)}
            sx={{ pl: 1.5 + depth * 2, borderRadius: 1 }}
        >
            <ListItemIcon sx={{ minWidth: 30 }}><Icon fontSize="small" /></ListItemIcon>
            <ListItemText primary={label} title={label} primaryTypographyProps={{ noWrap: true }} />
            <Typography variant="caption" color="text.secondary" sx={{ ml: 1 }}>{jobs}</Typography>
        </ListItemButton>
    );
    return (
        <Box
            component="nav"
            aria-label="Folders"
            sx={{
                order: -1,
                flex: '0 0 auto',
                boxSizing: 'border-box',
                width: { xs: '100%', md: 230 },
                maxHeight: { xs: 220, md: 'none' },
                overflowY: 'auto',
                alignSelf: 'flex-start',
                mr: { md: 2 },
                mb: { xs: 2, md: 0 },
                p: 1,
                backgroundColor: 'background.paper',
                border: '1px solid',
                borderColor: 'divider',
                borderRadius: 3,
            }}
        >
            <List disablePadding>
                {item('', 'All jobs', all, WorkspacesIcon)}
                {tree
                    .filter(({ path }) => {
                        // A folder shows its subfolders while it is open
                        const parent = path.split('/').slice(0, -1).join('/');
                        return !parent || isInside(selected, parent);
                    })
                    .map(({ path, jobs }) => {
                        const parts = path.split('/');
                        return item(path, parts[parts.length - 1], jobs, isInside(selected, path) ? FolderOpenIcon : FolderIcon, parts.length - 1);
                    })}
                {unfiled > 0 && item('/', 'No folder', unfiled, FolderOffIcon)}
            </List>
        </Box>
    );
};

const FolderField = ({ value, onChange, error }: { value: string; onChange: (value: string) => void; error?: ReactNode }) => (
    <Autocomplete
        freeSolo
        options={buildTree(useFolders()).map(({ path }) => path)}
        inputValue={value}
        onInputChange={(_, folder, reason) => {
            if (reason !== 'reset' || folder) onChange(folder);
        }}
        renderInput={params => (
            <TextField
                {...params}
                label="Folder"
                error={Boolean(error)}
                helperText={error || 'Use / for subfolders, like finance/reports. Leave empty for no folder.'}
            />
        )}
    />
);

export const FolderInput = () => {
    const { field, fieldState: { error } } = useInput({ source: 'folder', defaultValue: '' });
    return <FolderField value={field.value ?? ''} onChange={field.onChange} error={error?.message && <ValidationError error={error.message} />} />;
};

export const BulkMoveButton = () => {
    const { selectedIds, onUnselectItems } = useListContext();
    const notify = useNotify();
    const refresh = useRefresh();
    const [open, setOpen] = useState(false);
    const [saving, setSaving] = useState(false);
    const [folder, setFolder] = useState('');

    const move = async () => {
        setSaving(true);
        const errors: string[] = [];
        for (const id of selectedIds) {
            const url = `${apiUrl}/jobs/${encodeURIComponent(id)}`;
            try {
                const { allowed_actions: _, ...job } = (await httpClient(url)).json;
                await httpClient(url, { method: 'PUT', body: JSON.stringify({ ...job, folder }) });
            } catch (e: any) {
                errors.push(`${id}: ${e.body?.message || e.message}`);
            }
        }
        setSaving(false);
        const moved = selectedIds.length - errors.length;
        if (errors.length) {
            notify(`Moved ${moved} of ${selectedIds.length} jobs. ${errors[0]}`, { type: 'error' });
        } else {
            notify(moved === 1 ? 'Job moved' : `${moved} jobs moved`, { type: 'success' });
            onUnselectItems();
        }
        setOpen(false);
        refresh();
    };
    return (
        <>
            <RaButton label="Move to folder" onClick={() => { setFolder(''); setOpen(true); }}>
                <DriveFileMoveIcon />
            </RaButton>
            <Dialog open={open} onClose={() => setOpen(false)} fullWidth maxWidth="xs">
                <DialogTitle>Move {selectedIds.length === 1 ? '1 job' : `${selectedIds.length} jobs`}</DialogTitle>
                <DialogContent>
                    <Box sx={{ pt: 1 }}><FolderField value={folder} onChange={setFolder} error={folderError(folder)} /></Box>
                </DialogContent>
                <DialogActions>
                    <Button onClick={() => setOpen(false)}>Cancel</Button>
                    <Button variant="contained" onClick={move} disabled={saving || Boolean(folderError(folder))}>Move</Button>
                </DialogActions>
            </Dialog>
        </>
    );
};
