import { useState } from 'react';
import {
    useNotify,
    Button,
    useUnselectAll,
    useRefresh,
    useListContext,
} from 'react-admin';
import { apiUrl, httpClient } from '../dataProvider';
import RunIcon from '@mui/icons-material/PlayArrow';

const BulkToggleButton = ({...props}: any) => {
    const notify = useNotify();
    const refresh = useRefresh();
    const unselectAll = useUnselectAll('jobs');
    const { selectedIds } = useListContext();
    const [loading, setLoading] = useState(false);
    const toggleMany = () => {
        for(let id of selectedIds) {
            setLoading(true);
            httpClient(`${apiUrl}/jobs/${id}/toggle`, { method: 'POST' })
                .then(() => {
                    notify('Job toggled');
                })
                .catch((e) => {
                    notify(`${id}: ${e.message}`, { type: 'error' });
                })
                .finally(() => {
                    setLoading(false);
                    refresh();
                });
        }
        unselectAll();
    };
    return (
        <Button 
            label="Toggle"
            title='Enable/disable execution of selected jobs'
            onClick={toggleMany}
            disabled={loading}
        >
            <RunIcon/>
        </Button>
    );
};

export default BulkToggleButton;
