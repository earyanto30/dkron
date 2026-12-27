import FileCopyIcon from '@mui/icons-material/FileCopy';
import { Button, useCreatePath, useRecordContext } from 'react-admin';
import { Link } from 'react-router-dom';
import { canUseJob } from '../access';

// What belongs to the original job: its results, owner and the jobs that run after it.
const copyJob = ({
    id, owner, status, next, success_count, error_count, last_success, last_error, dependent_jobs, allowed_actions, ...job
}: any) => ({
    ...job,
    name: `${job.name}-copy`,
    displayname: job.displayname && `${job.displayname} (copy)`,
});

// Opens the form to create a job with the configuration of this one.
export const DuplicateButton = () => {
    const record = useRecordContext();
    const createPath = useCreatePath();
    if (!record || !canUseJob(record, 'edit')) return null;
    return (
        <Button
            component={Link}
            // Not in the URL, because scripts can be long
            to={createPath({ resource: 'jobs', type: 'create' })}
            state={{ record: copyJob(record), _scrollToTop: true }}
            label="Duplicate"
            title="Duplicate"
            onClick={(event: any) => event.stopPropagation()}
        >
            <FileCopyIcon />
        </Button>
    );
};
